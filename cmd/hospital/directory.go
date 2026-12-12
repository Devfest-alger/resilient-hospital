package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/hpke"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/Devfest-alger/resilient-hospital/internal/envelope"
	"github.com/Devfest-alger/resilient-hospital/internal/network/directory"
)

const directoryUsage = `usage:
  hospital directory keygen -name <hospital> -out <folder>
  hospital directory create -draft <draft.yaml> -out <file>
  hospital directory show   -file <file>
  hospital directory add-member -file <trusted list> -member <member.yaml> -out <file>
  hospital directory sign   -file <file> -key <hospital.key>
  hospital directory check  -trusted <trusted list> -file <file>
  hospital directory propose -config <gateway.yaml> -file <file>   on a gateway: agree on it with the hospitals
  hospital directory invite  -config <gateway.yaml> -name <name>   on a gateway: a code for one new hospital, 30 minutes, once
  hospital directory requests -config <gateway.yaml>               on a gateway: join requests at every hospital
  hospital directory agreed  -config <gateway.yaml>                on a gateway: the list it trusts now
  hospital directory approve -config <gateway.yaml> -at <hospital> -request <id> -fingerprint <hex>
  hospital directory import -data <folder> -file <file> [-fingerprint <hex>]
  hospital directory nebula-ca -data <folder>`

// storedDirectory is the accepted list inside a node's data folder. Copy it to
// export it.
const storedDirectory = "directory.signed"

// keyFile is a hospital's private keys. It never leaves the hospital.
type keyFile struct {
	Name       string `yaml:"name"`
	SigningKey string `yaml:"private_signing_seed"`
	SealingKey string `yaml:"private_sealing_key"`
}

// runDirectory handles the signed list of members, offline, through files.
func runDirectory(args []string, out, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New(directoryUsage)
	}
	flags := flag.NewFlagSet("hospital directory "+args[0], flag.ContinueOnError)
	flags.SetOutput(stderr)
	name := flags.String("name", "", "hospital name")
	outPath := flags.String("out", "", "output")
	draftPath := flags.String("draft", "", "YAML draft")
	file := flags.String("file", "", "list file")
	keyPath := flags.String("key", "", "private key file")
	data := flags.String("data", "", "the node's data folder")
	fingerprint := flags.String("fingerprint", "", "checked by a person, for the first list only")
	memberPath := flags.String("member", "", "YAML: the new member, public keys only")
	trusted := flags.String("trusted", "", "the list this node trusts now")
	configPath := flags.String("config", "", "the gateway's configuration file")
	at := flags.String("at", "", "the hospital whose door holds the request")
	request := flags.String("request", "", "the request's id")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	need := func(values ...string) error {
		for _, v := range values {
			if v == "" {
				return errors.New(directoryUsage)
			}
		}
		if flags.NArg() > 0 {
			return errors.New(directoryUsage)
		}
		return nil
	}

	switch args[0] {
	case "keygen":
		if err := need(*name, *outPath); err != nil {
			return err
		}
		return keygen(*name, *outPath, out)
	case "create":
		if err := need(*draftPath, *outPath); err != nil {
			return err
		}
		return create(*draftPath, *outPath, out)
	case "show":
		if err := need(*file); err != nil {
			return err
		}
		return show(*file, out)
	case "add-member":
		if err := need(*file, *memberPath, *outPath); err != nil {
			return err
		}
		return addMember(*file, *memberPath, *outPath, out)
	case "agreed":
		if err := need(*configPath); err != nil {
			return err
		}
		return showAgreed(*configPath, out, stderr)
	case "requests":
		if err := need(*configPath); err != nil {
			return err
		}
		return listRequests(*configPath, out, stderr)
	case "approve":
		if err := need(*configPath, *at, *request, *fingerprint); err != nil {
			return err
		}
		return approveRequest(*configPath, *at, *request, *fingerprint, out, stderr)
	case "invite":
		if err := need(*configPath, *name); err != nil {
			return err
		}
		return inviteHospital(*configPath, *name, out, stderr)
	case "propose":
		if err := need(*configPath, *file); err != nil {
			return err
		}
		return proposeList(*configPath, *file, out, stderr)
	case "check":
		if err := need(*trusted, *file); err != nil {
			return err
		}
		return check(*trusted, *file, out)
	case "sign":
		if err := need(*file, *keyPath); err != nil {
			return err
		}
		return sign(*file, *keyPath, out)
	case "import":
		if err := need(*data, *file); err != nil {
			return err
		}
		return importList(*data, *file, *fingerprint, out)
	case "nebula-ca":
		if err := need(*data); err != nil {
			return err
		}
		return nebulaCAs(*data, out)
	default:
		return errors.New(directoryUsage)
	}
}

func keygen(name, folder string, out io.Writer) error {
	if name != filepath.Base(name) || strings.HasPrefix(name, ".") {
		return fmt.Errorf("%q is not a hospital name", name)
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	sealing, err := envelope.KEM().GenerateKey()
	if err != nil {
		return err
	}
	secret, err := sealing.Bytes()
	if err != nil {
		return err
	}
	b64 := base64.StdEncoding.EncodeToString
	text, err := yaml.Marshal(keyFile{name, b64(private.Seed()), b64(secret)})
	if err != nil {
		return err
	}
	// O_EXCL: losing a key by running this twice must be impossible.
	f, err := os.OpenFile(filepath.Join(folder, name+".key"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(text)
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	// Only the public half is printed, ready to paste into a draft.
	_, err = fmt.Fprintf(out, "signing_key: %s\nsealing_key: %s\n", b64(public), b64(sealing.PublicKey().Bytes()))
	return err
}

type draftMember struct {
	Name         string `yaml:"name"`
	Type         string `yaml:"type"`
	Address      string `yaml:"address"`
	Range        string `yaml:"range"`
	NebulaCAFile string `yaml:"nebula_ca_file"` // relative to the draft
	SigningKey   string `yaml:"signing_key"`
	SealingKey   string `yaml:"sealing_key"`
}

type draftFile struct {
	Version  uint64        `yaml:"version"`
	Founders []string      `yaml:"founders"`
	Rule     string        `yaml:"rule"` // "majority", or empty: two founders
	Members  []draftMember `yaml:"members"`
}

// readMember turns a draft member into a member: public keys only, the
// authority certificate read from a file next to the draft.
func readMember(dir string, m draftMember) (directory.Member, error) {
	member := directory.Member{Name: m.Name, Type: m.Type}
	var err error
	if member.Address, err = netip.ParseAddr(m.Address); err != nil {
		return member, fmt.Errorf("%s: address: %w", m.Name, err)
	}
	if member.Range, err = netip.ParsePrefix(m.Range); err != nil {
		return member, fmt.Errorf("%s: range: %w", m.Name, err)
	}
	if m.NebulaCAFile != "" {
		ca, err := os.ReadFile(filepath.Join(dir, m.NebulaCAFile))
		if err != nil {
			return member, fmt.Errorf("%s: %w", m.Name, err)
		}
		member.NebulaCA = string(ca)
	}
	if member.SigningKey, err = base64.StdEncoding.DecodeString(m.SigningKey); err != nil {
		return member, fmt.Errorf("%s: signing_key: %w", m.Name, err)
	}
	if member.SealingKey, err = base64.StdEncoding.DecodeString(m.SealingKey); err != nil {
		return member, fmt.Errorf("%s: sealing_key: %w", m.Name, err)
	}
	return member, nil
}

// addMember drafts the next list: the trusted one, one version up, with one
// new member. Nothing private is read: the newcomer sends public keys only.
func addMember(trustedPath, memberPath, outPath string, out io.Writer) error {
	raw, err := os.ReadFile(trustedPath)
	if err != nil {
		return err
	}
	current, err := directory.Load(raw)
	if err != nil {
		return fmt.Errorf("trusted list %s: %w", trustedPath, err)
	}
	text, err := os.ReadFile(memberPath)
	if err != nil {
		return err
	}
	var m draftMember
	dec := yaml.NewDecoder(bytes.NewReader(text))
	dec.KnownFields(true)
	if err := dec.Decode(&m); err != nil {
		return fmt.Errorf("member %s: %w", memberPath, err)
	}
	member, err := readMember(filepath.Dir(memberPath), m)
	if err != nil {
		return err
	}
	if _, exists := current.Member(member.Name); exists {
		return fmt.Errorf("%s is already in the list", member.Name)
	}
	c := current.Content()
	c.Version++
	c.Members = append(c.Members, member)
	list, err := directory.New(c)
	if err != nil {
		return err
	}
	if err := writeFile(outPath, list); err != nil {
		return err
	}
	who, need := directory.Signers(current.Content())
	fmt.Fprintf(out, "draft of version %d with %s; it needs %d signatures of: %s\n", c.Version, member.Name, need, strings.Join(who, ", "))
	return show(outPath, out)
}

// check says whether a signed file would be accepted after the trusted list,
// and which signatures are still missing.
func check(trustedPath, file string, out io.Writer) error {
	t, err := os.ReadFile(trustedPath)
	if err != nil {
		return err
	}
	current, err := directory.Load(t)
	if err != nil {
		return fmt.Errorf("trusted list %s: %w", trustedPath, err)
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	good, need, err := current.Signed(raw)
	if err != nil {
		return err
	}
	who, _ := directory.Signers(current.Content())
	var missing []string
	for _, name := range who {
		if !slices.Contains(good, name) {
			missing = append(missing, name)
		}
	}
	fmt.Fprintf(out, "signed by %d of the %d needed: %s\n", len(good), need, strings.Join(good, ", "))
	if _, err := current.Update(raw); err != nil {
		fmt.Fprintf(out, "not accepted yet: %v\nmay still sign: %s\n", err, strings.Join(missing, ", "))
		return errors.New("not accepted")
	}
	fmt.Fprintln(out, "accepted: it can be imported")
	return nil
}

func create(draftPath, outPath string, out io.Writer) error {
	raw, err := os.ReadFile(draftPath)
	if err != nil {
		return err
	}
	var d draftFile
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&d); err != nil {
		return fmt.Errorf("draft %s: %w", draftPath, err)
	}
	c := directory.Content{Version: d.Version, Founders: d.Founders, Rule: d.Rule}
	for _, m := range d.Members {
		member, err := readMember(filepath.Dir(draftPath), m)
		if err != nil {
			return err
		}
		c.Members = append(c.Members, member)
	}
	list, err := directory.New(c)
	if err != nil {
		return err
	}
	if err := writeFile(outPath, list); err != nil {
		return err
	}
	return show(outPath, out)
}

// show prints what a file says, so people can read it before signing.
func show(file string, out io.Writer) error {
	raw, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	c, signers, err := directory.Inspect(raw)
	if err != nil {
		return err
	}
	fp, err := directory.Fingerprint(raw)
	if err != nil {
		return err
	}
	rule := "two founders sign the next list"
	if c.Rule == directory.Majority {
		rule = "a majority of the hospitals sign the next list"
	}
	fmt.Fprintf(out, "version: %d\nfingerprint: %s\nfounders: %s\nrule: %s\nsignatures claimed by: %s\n",
		c.Version, fp, strings.Join(c.Founders, ", "), rule, strings.Join(signers, ", "))
	for _, m := range c.Members {
		fmt.Fprintf(out, "  %s  %s  %s  signing_key %s\n", m.Name, m.Type, m.Address, base64.StdEncoding.EncodeToString(m.SigningKey))
	}
	return nil
}

func sign(file, keyPath string, out io.Writer) error {
	name, key, err := readSigningKey(keyPath)
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	signed, err := directory.Sign(raw, name, key)
	if err != nil {
		return err
	}
	if err := writeFile(file, signed); err != nil {
		return err
	}
	return show(file, out)
}

// readSigningKey reads a hospital's key file. Its errors never repeat the
// file's content.
func readSigningKey(path string) (string, ed25519.PrivateKey, error) {
	text, err := os.ReadFile(path)
	if err != nil {
		return "", nil, err
	}
	var k keyFile
	if err := yaml.Unmarshal(text, &k); err != nil {
		return "", nil, fmt.Errorf("key file %s is not readable", path)
	}
	seed, err := base64.StdEncoding.DecodeString(k.SigningKey)
	if err != nil || len(seed) != ed25519.SeedSize {
		return "", nil, fmt.Errorf("key file %s holds no signing key", path)
	}
	return k.Name, ed25519.NewKeyFromSeed(seed), nil
}

// readSealingKey reads the hospital's private sealing key: it opens what
// other hospitals lock for it.
func readSealingKey(path string) (hpke.PrivateKey, error) {
	text, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var k keyFile
	if err := yaml.Unmarshal(text, &k); err != nil {
		return nil, fmt.Errorf("key file %s is not readable", path)
	}
	secret, err := base64.StdEncoding.DecodeString(k.SealingKey)
	if err != nil {
		return nil, fmt.Errorf("key file %s holds no sealing key", path)
	}
	key, err := envelope.KEM().NewPrivateKey(secret)
	if err != nil {
		return nil, fmt.Errorf("key file %s holds no sealing key", path)
	}
	return key, nil
}

func importList(data, file, fingerprint string, out io.Writer) error {
	raw, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	stored := filepath.Join(data, storedDirectory)
	var next, current *directory.List
	old, err := os.ReadFile(stored)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if fingerprint == "" {
			return errors.New("this node has no list yet: check the fingerprint with the other hospitals, then pass -fingerprint")
		}
		next, err = directory.Found(raw, fingerprint)
	case err != nil:
		return err
	default:
		if current, err = directory.Load(old); err != nil {
			return fmt.Errorf("stored list %s: %w", stored, err)
		}
		next, err = current.Update(raw)
	}
	if err != nil {
		return err
	}
	if err := os.MkdirAll(data, 0o700); err != nil {
		return err
	}
	if err := writeFile(stored, next.File()); err != nil {
		return err
	}
	fmt.Fprintf(out, "accepted version %d\n", next.Version())
	if current != nil {
		if changed := directory.KeyChanges(current, next); len(changed) > 0 {
			fmt.Fprintf(out, "keys changed: %s\n", strings.Join(changed, ", "))
		}
	}
	return nil
}

// nebulaCAs prints what the node's pki.ca must hold, from the accepted list.
func nebulaCAs(data string, out io.Writer) error {
	stored := filepath.Join(data, storedDirectory)
	raw, err := os.ReadFile(stored)
	if err != nil {
		return err
	}
	list, err := directory.Load(raw)
	if err != nil {
		return fmt.Errorf("stored list %s: %w", stored, err)
	}
	_, err = io.WriteString(out, list.NebulaCAs())
	return err
}

// writeFile replaces a file in one step: a power cut leaves the old or the new.
func writeFile(path string, content []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".directory-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // does nothing once renamed
	_, err = f.Write(content)
	if err := errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
