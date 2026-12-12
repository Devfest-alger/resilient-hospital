// Command tool runs the attacks of issue #18 that need the stored bytes
// themselves. It works on copies taken from the running hospitals with
// "podman cp", never on their live files, and uses the demo's generated keys
// (invented, demo only). Each command prints one line and exits 0 when the
// attack failed, as it should, and 1 when it succeeded.
//
//	tool flip    <entries.db> <network.signed>             attack 3: one byte changed
//	tool foreign <entries.db> <network.signed> <name> <key> attack 5: another's record
//	tool edit    <audit.db> <line>                          attack 7: edit an audit line
//	tool denied  <audit.db> <action> <reason>               attack 1: count refusals
package main

import (
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/Devfest-alger/resilient-hospital/internal/envelope"
	"github.com/Devfest-alger/resilient-hospital/internal/network/directory"
	"go.yaml.in/yaml/v3"
	_ "modernc.org/sqlite"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Println("ATTACK SUCCEEDED or could not run:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: tool flip|foreign|edit|denied ...")
	}
	switch {
	case args[0] == "flip" && len(args) == 3:
		return flip(args[1], args[2])
	case args[0] == "foreign" && len(args) == 5:
		return foreign(args[1], args[2], args[3], args[4])
	case args[0] == "edit" && len(args) == 3:
		return edit(args[1], args[2])
	case args[0] == "denied" && len(args) == 4:
		return denied(args[1], args[2], args[3])
	}
	return errors.New("usage: tool flip|foreign|edit|denied ...")
}

func list(path string) (*directory.List, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return directory.Load(raw)
}

func stored(path string) ([][]byte, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := db.Query(`SELECT entry FROM entries ORDER BY position`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var all [][]byte
	for rows.Next() {
		var b []byte
		if err := rows.Scan(&b); err != nil {
			return nil, err
		}
		all = append(all, b)
	}
	return all, rows.Err()
}

// flip: the last sealed record as stored, then one byte of it changed in
// every position in turn. The original must pass, every changed copy fail.
func flip(entries, network string) error {
	l, err := list(network)
	if err != nil {
		return err
	}
	all, err := stored(entries)
	if err != nil {
		return err
	}
	var record []byte
	for _, e := range slices.Backward(all) {
		if _, err := envelope.Verify(e, l); err == nil {
			record = e
			break
		}
	}
	if record == nil {
		return errors.New("no sealed record stored yet")
	}
	for i := range record {
		changed := slices.Clone(record)
		changed[i] ^= 0x01
		if _, err := envelope.Verify(changed, l); err == nil {
			return fmt.Errorf("byte %d changed, still accepted", i)
		}
	}
	fmt.Printf("refused: a real %d-byte record, each byte changed in turn (%d tries), none accepted\n", len(record), len(record))
	return nil
}

// foreign: a record this hospital stores but is not a receiver of, opened
// with this hospital's own sealing key.
func foreign(entries, network, name, keyFile string) error {
	l, err := list(network)
	if err != nil {
		return err
	}
	text, err := os.ReadFile(keyFile)
	if err != nil {
		return err
	}
	var k struct {
		Sealing string `yaml:"private_sealing_key"`
	}
	if err := yaml.Unmarshal(text, &k); err != nil {
		return err
	}
	secret, err := base64.StdEncoding.DecodeString(k.Sealing)
	if err != nil {
		return err
	}
	key, err := envelope.KEM().NewPrivateKey(secret)
	if err != nil {
		return err
	}
	all, err := stored(entries)
	if err != nil {
		return err
	}
	tried := 0
	for _, raw := range all {
		e, err := envelope.Verify(raw, l)
		if err != nil || slices.Contains(e.Receivers(), name) {
			continue
		}
		tried++
		if _, _, err := e.Open(name, key, time.Now()); err == nil {
			return fmt.Errorf("%s opened %s's record %s", name, e.Header().Hospital, e.Header().EntryID)
		}
	}
	if tried == 0 {
		return fmt.Errorf("%s stores no record locked for others", name)
	}
	fmt.Printf("cannot open: %s stores %d records locked for other hospitals, opens none\n", name, tried)
	return nil
}

// edit: what someone with the disk could do: remove the append-only guard
// and change one line's reason.
func edit(path, line string) error {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return err
	}
	defer db.Close()
	for _, q := range []string{`DROP TRIGGER IF EXISTS audit_no_update`,
		`UPDATE audit_log SET reason = 'nothing happened' WHERE seq = ` + line} {
		if _, err := db.Exec(q); err != nil {
			return err
		}
	}
	fmt.Printf("line %s edited on the copy\n", line)
	return nil
}

func denied(path, action, reason string) error {
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		return err
	}
	defer db.Close()
	var n int
	var who string
	err = db.QueryRow(`SELECT count(*), coalesce(max(who), '') FROM audit_log WHERE action = ? AND decision = 'denied' AND reason = ?`, action, reason).Scan(&n, &who)
	if err != nil {
		return err
	}
	if n == 0 {
		return errors.New("no audit line for the refusal")
	}
	fmt.Printf("logged: %d refused %s by %s\n", n, action, who)
	return nil
}
