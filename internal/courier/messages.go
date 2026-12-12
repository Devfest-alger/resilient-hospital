package courier

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/hpke"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/Devfest-alger/resilient-hospital/internal/envelope"
	"github.com/Devfest-alger/resilient-hospital/internal/network/queue"
	"github.com/Devfest-alger/resilient-hospital/internal/quarantine"
)

// TypeMessage is the entry type of a message between hospitals (#8) sealed
// to travel in a bundle. It never goes into a patient file.
const TypeMessage = "message"

// messageFile is the file ID a message entry carries: an entry needs one, and
// a message belongs to no patient file.
const messageFile = "messages"

// message is the locked content of a message entry: the outbox message as
// the peer port would carry it, without its ID, which is the entry's ID.
type message struct {
	ID     string `cbor:"id"`
	Part   int    `cbor:"part"`
	Parts  int    `cbor:"parts"`
	Digest []byte `cbor:"digest"`
	To     string `cbor:"to"`
	Kind   string `cbor:"kind"`
	At     string `cbor:"at"`
	Body   []byte `cbor:"body"`
}

// sealMessage seals an outbox message as an entry that only the hospital
// called m.To can open. The courier carrying it cannot read it.
func sealMessage(self string, m queue.Outgoing, to hpke.PublicKey, signer ed25519.PrivateKey, now, expires time.Time) ([][]byte, error) {
	const chunk = queue.MaxBody / 2
	parts := (len(m.Body) + chunk - 1) / chunk
	if parts == 0 {
		parts = 1
	}
	digest := sha256.Sum256(m.Body)
	var entries [][]byte
	for i := 0; i < parts; i++ {
		start, end := i*chunk, min((i+1)*chunk, len(m.Body))
		content, err := encMode.Marshal(message{ID: m.ID, Part: i, Parts: parts, Digest: digest[:], To: m.To, Kind: m.Kind, At: m.CreatedAt, Body: m.Body[start:end]})
		if err != nil {
			return nil, err
		}
		h := envelope.Header{Version: envelope.Version, EntryID: m.ID + "." + strconv.Itoa(i), FileID: messageFile, Type: TypeMessage, Hospital: self, Author: "gateway", CreatedAt: now.Unix(), ExpiresAt: expires.Unix()}
		raw, err := envelope.Seal(h, content, map[string]hpke.PublicKey{m.To: to}, signer)
		if err != nil {
			return nil, err
		}
		entries = append(entries, raw)
	}
	return entries, nil
}

// Messages is the Holder of a receiving gateway. A message entry is opened
// and stored in the inbox through Accept, the same way as a message that came
// over the network: once per sender and ID, whichever came first. Any other
// entry goes to Records, the waiting area, where a person decides.
type Messages struct {
	DB        *sql.DB // durable, bounded fragment assembly in courier_parts
	Self      string
	Key       hpke.PrivateKey    // Self's sealing key
	Directory envelope.Directory // the signed list
	// Accept stores a message: (*queue.Queue).Accept.
	Accept func(ctx context.Context, from string, m queue.Message) error
	// Records holds every other entry. Nil: only messages are taken in.
	Records Holder
	Now     func() time.Time
}

// Hold implements Holder.
func (h *Messages) Hold(ctx context.Context, in quarantine.Incoming) error {
	if in.Type != TypeMessage {
		if h.Records == nil {
			return errors.New("only messages are taken in here")
		}
		return h.Records.Hold(ctx, in)
	}
	if h.DB == nil || h.Accept == nil || h.Key == nil || h.Directory == nil || h.Now == nil {
		return errors.New("not set up to take messages in")
	}
	// The sender is the entry's signer, from the signed list, never what a
	// field says.
	e, err := envelope.Verify(in.Payload, h.Directory)
	if err != nil {
		return err
	}
	eh := e.Header()
	if eh.Hospital != in.From || eh.EntryID != in.EntryID || eh.Type != TypeMessage || eh.FileID != messageFile {
		return errors.New("the entry does not match what was checked")
	}
	content, _, err := e.Open(h.Self, h.Key, h.Now())
	if err != nil {
		return err
	}
	var m message
	if err := decMode.Unmarshal(content, &m); err != nil {
		return errors.New("malformed message")
	}
	if again, err := encMode.Marshal(m); err != nil || !bytes.Equal(again, content) {
		return errors.New("malformed message: not written the one allowed way")
	}
	if m.To != h.Self {
		return fmt.Errorf("message addressed to %q", m.To)
	}
	if _, err := ulid.ParseStrict(m.ID); err != nil {
		return errors.New("invalid message ID")
	}
	if m.Parts < 1 || m.Parts > 2 || m.Part < 0 || m.Part >= m.Parts || len(m.Digest) != sha256.Size || len(m.Body) > queue.MaxBody/2 || eh.EntryID != m.ID+"."+strconv.Itoa(m.Part) {
		return errors.New("invalid message fragment")
	}
	body, complete, err := h.assemble(ctx, eh.Hospital, m, content)
	if err != nil || !complete {
		return err
	}
	return h.Accept(ctx, eh.Hospital, queue.Message{ID: m.ID, To: m.To, Kind: m.Kind, At: m.At, Body: body})
}

// assemble commits each authenticated fragment before reporting it held. Every
// fragment binds the entire message metadata and digest; conflicting copies
// cannot replace durable bytes, including across receiver restarts.
func (h *Messages) assemble(ctx context.Context, from string, m message, content []byte) ([]byte, bool, error) {
	tx, err := h.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO courier_parts (sender,message_id,part,content) VALUES (?,?,?,?) ON CONFLICT DO NOTHING`, from, m.ID, m.Part, content); err != nil {
		return nil, false, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT part,content FROM courier_parts WHERE sender=? AND message_id=? ORDER BY part`, from, m.ID)
	if err != nil {
		return nil, false, err
	}
	var body []byte
	count := 0
	for rows.Next() {
		var part int
		var raw []byte
		if err := rows.Scan(&part, &raw); err != nil {
			rows.Close()
			return nil, false, err
		}
		var p message
		if err := decMode.Unmarshal(raw, &p); err != nil {
			rows.Close()
			return nil, false, err
		}
		if p.ID != m.ID || p.To != m.To || p.Kind != m.Kind || p.At != m.At || p.Parts != m.Parts || !bytes.Equal(p.Digest, m.Digest) || part != p.Part || (part == m.Part && !bytes.Equal(raw, content)) {
			rows.Close()
			return nil, false, errors.New("conflicting message fragments")
		}
		body = append(body, p.Body...)
		count++
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	complete := count == m.Parts
	if complete {
		sum := sha256.Sum256(body)
		if len(body) > queue.MaxBody || !bytes.Equal(sum[:], m.Digest) {
			return nil, false, errors.New("message digest mismatch")
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	return body, complete, nil
}
