package colabmodel

import (
	"bytes"
	"encoding/hex"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"io"
	"os"
	"testing"
)

// The browser differential builds this test binary from the checkout. Its two
// stdin modes replace the browser_conformance and browser_authority examples
// at 1e9574057bc952de5a39f7993209a4660060f6b6. No product command exposes them.
func TestMain(m *testing.M) {
	if len(os.Args) != 2 || (os.Args[1] != "browser_conformance" && os.Args[1] != "browser_authority") {
		os.Exit(m.Run())
	}
	result, err := browserReply(os.Args[1], os.Stdin)
	if err != nil {
		os.Exit(1)
	}
	if _, err := os.Stdout.Write(result); err != nil {
		os.Exit(1)
	}
}

func browserReply(mode string, input io.Reader) ([]byte, error) {
	limit := int64(2 << 20)
	if mode == "browser_authority" {
		limit = 16 << 10
	}
	raw, err := io.ReadAll(io.LimitReader(input, limit+1))
	if err != nil || int64(len(raw)) > limit {
		return nil, ErrInvalid
	}
	if mode == "browser_authority" {
		return browserAuthority(raw)
	}
	var batch struct {
		Seal  *bool         `json:"seal"`
		Cases []browserCase `json:"cases"`
	}
	if mode != "browser_conformance" || json.Unmarshal(raw, &batch, json.RejectUnknownMembers(true)) != nil || batch.Seal == nil || len(batch.Cases) == 0 || len(batch.Cases) > 6 {
		return nil, ErrInvalid
	}
	answers := make([]jsontext.Value, 0, len(batch.Cases))
	for _, item := range batch.Cases {
		answer, err := item.verifyOrSeal(*batch.Seal)
		if err != nil {
			return nil, err
		}
		answers = append(answers, answer)
	}
	return json.Marshal(answers)
}

type browserCase struct {
	Envelope  jsontext.Value `json:"envelope"`
	Public    string         `json:"public"`
	Secret    string         `json:"secret"`
	Plaintext *string        `json:"plaintext"`
	Seed      string         `json:"seed,omitzero"`
}

func fixtureKey(value string) (key [32]byte, ok bool) {
	if len(value) != 64 {
		return key, false
	}
	_, err := hex.Decode(key[:], []byte(value))
	return key, err == nil
}

func (item browserCase) verifyOrSeal(seal bool) (jsontext.Value, error) {
	env, err := ParseObjectJSON(item.Envelope)
	if err != nil {
		return nil, err
	}
	header, err := env.Header()
	if err != nil {
		return nil, err
	}
	secret, s := fixtureKey(item.Secret)
	public, p := fixtureKey(item.Public)
	if !s || !p || item.Plaintext == nil || len(*item.Plaintext) > 128 {
		return nil, ErrInvalid
	}
	plaintext, err := hex.DecodeString(*item.Plaintext)
	if err != nil {
		return nil, ErrInvalid
	}
	if seal {
		seed, ok := fixtureKey(item.Seed)
		if !ok || SigningPublicKey(seed) != public {
			return nil, ErrInvalid
		}
		fresh, err := SealObject(header.Context, secret, seed, plaintext)
		if err != nil {
			return nil, err
		}
		return fresh.JSONV1()
	}
	opened, err := env.OpenObject(header.Context, secret, public)
	if err != nil || !bytes.Equal(opened, plaintext) {
		return nil, ErrInvalid
	}
	return jsontext.Value("true"), nil
}

type browserAuthorityInput struct {
	Seed          string         `json:"seed"`
	Space         string         `json:"space"`
	Payload       string         `json:"payload"`
	Page          string         `json:"page"`
	Wrap          jsontext.Value `json:"wrap"`
	RecipientSeed string         `json:"recipientSeed"`
	EpochKey      string         `json:"epochKey"`
}

func browserAuthority(raw []byte) ([]byte, error) {
	var v browserAuthorityInput
	if json.Unmarshal(raw, &v, json.RejectUnknownMembers(true)) != nil {
		return nil, ErrInvalid
	}
	owner, a := fixtureKey(v.Seed)
	recipientSeed, b := fixtureKey(v.RecipientSeed)
	key, c := fixtureKey(v.EpochKey)
	if !a || !b || !c {
		return nil, ErrInvalid
	}
	public := SigningPublicKey(owner)
	genesis, err := SignStatement(v.Space, nil, "member.add", []byte(v.Payload), owner)
	if err != nil {
		return nil, err
	}
	verified, err := genesis.VerifyNext(v.Space, public, nil)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(map[string]string{"pageId": v.Page, "mode": "shared"}, json.Deterministic(true))
	if err != nil {
		return nil, err
	}
	next, err := SignStatement(v.Space, &verified.Head, "page.history", payload, owner)
	if err != nil {
		return nil, err
	}
	fixture, err := ParseWrapJSON(v.Wrap)
	if err != nil {
		return nil, err
	}
	header, err := fixture.Header()
	if err != nil {
		return nil, err
	}
	recipient, err := NewRecipientKey(recipientSeed)
	if err != nil || recipient.PublicKey() != header.RecipientKey {
		return nil, ErrInvalid
	}
	var result struct {
		Statements [2]jsontext.Value `json:"statements"`
		Wraps      [2]jsontext.Value `json:"wraps"`
	}
	for i, statement := range []*StatementEnvelope{genesis, next} {
		if result.Statements[i], err = statement.JSON(); err != nil {
			return nil, err
		}
		wrap, err := SealWrap(header, key, owner)
		if err != nil {
			return nil, err
		}
		if opened, err := wrap.Open(header, recipient, public); err != nil || opened != key {
			return nil, ErrInvalid
		}
		if result.Wraps[i], err = wrap.JSON(); err != nil {
			return nil, err
		}
	}
	return json.Marshal(result)
}

func TestBrowserPeerAcceptsSixOpensAndRejectsWholeInvalidBatch(t *testing.T) {
	v, raw := objectFixture(t)
	item := browserCase{Envelope: raw, Public: v.Public, Secret: v.Master, Plaintext: &v.Plaintext}
	request := func(seal bool, cases ...browserCase) []byte {
		t.Helper()
		b, err := json.Marshal(map[string]any{"seal": seal, "cases": cases})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	run := func(input []byte) ([]byte, error) {
		return browserReply("browser_conformance", bytes.NewReader(input))
	}
	full := request(false, item, item, item, item, item, item)
	if result, err := run(full); err != nil || string(result) != "[true,true,true,true,true,true]" {
		t.Fatalf("six opens: %s, %v", result, err)
	}
	wrong := item
	wrong.Secret = v.Public
	badSeed := item
	badSeed.Seed = v.Public
	for name, input := range map[string][]byte{
		"empty":             request(false),
		"seven":             request(false, item, item, item, item, item, item, item),
		"second open fails": request(false, item, wrong),
		"missing seed":      request(true, item),
		"wrong signer":      request(true, badSeed),
		"trailing":          append(bytes.Clone(full), '0'),
		"oversize":          append(bytes.Repeat([]byte(" "), 2<<20), full...),
		"unknown field":     append([]byte(`{"other":0,`), full[1:]...),
		"duplicate field":   append([]byte(`{"seal":false,`), full[1:]...),
	} {
		t.Run(name, func(t *testing.T) {
			if result, err := run(input); err == nil || result != nil {
				t.Fatal("expected refusal without partial output")
			}
		})
	}
}

func TestBrowserAuthorityRequiresMatchingRecipient(t *testing.T) {
	v, _, _, _ := authorityFixture(t)
	input := browserAuthorityInput{Seed: v.Seed, Space: v.Space, Payload: v.Payload, Page: v.Page, Wrap: jsontext.Value(v.Wrap), RecipientSeed: v.RecipientSeed, EpochKey: v.EpochKey}
	run := func() ([]byte, error) {
		t.Helper()
		raw, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		return browserReply("browser_authority", bytes.NewReader(raw))
	}
	raw, err := run()
	if err != nil {
		t.Fatal(err)
	}
	var out map[string][]jsontext.Value
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"statements", "wraps"} {
		pair := out[name]
		if len(pair) != 2 || bytes.Equal(pair[0], pair[1]) {
			t.Fatalf("expected two distinct %s", name)
		}
	}
	input.RecipientSeed = v.Public
	if result, err := run(); err == nil || result != nil {
		t.Fatal("accepted a different recipient")
	}
}
