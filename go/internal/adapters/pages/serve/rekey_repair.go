package serve

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/objectchannel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pagecheck"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

const attachmentScheme = "colab-attachment:"

// repairReferences points every complete img src naming old (or, when
// short, its 8-digit prefix) at new, leaving every other byte untouched, as
// Rust's repair_references does. Unusual markup refuses the repair (false)
// rather than guessing; the page checker then confirms no old reference is
// left.
func repairReferences(source, old, new string, short bool) (string, bool) {
	matches := func(value string) bool {
		token, ok := strings.CutPrefix(value, attachmentScheme)
		return ok && (token == old || short && token == old[:8])
	}
	ranges, ok := imageSources(source)
	if !ok {
		return "", false
	}
	var b strings.Builder
	from := 0
	for _, r := range ranges {
		if !matches(source[r[0]:r[1]]) {
			continue
		}
		b.WriteString(source[from:r[0]])
		b.WriteString(attachmentScheme + new)
		from = r[1]
	}
	b.WriteString(source[from:])
	repaired := b.String()
	report, err := pagecheck.Check(repaired)
	if err != nil {
		return "", false
	}
	for _, ref := range report.References {
		if ref.Token == old || short && ref.Token == old[:8] {
			return "", false
		}
	}
	return repaired, true
}

// imageSources lists the byte ranges of img src attribute values. Comments
// are skipped; an unterminated tag, comment or quote refuses.
func imageSources(source string) ([][2]int, bool) {
	var out [][2]int
	lower := strings.ToLower(source)
	at := 0
	for {
		i := strings.IndexByte(source[at:], '<')
		if i < 0 {
			return out, true
		}
		at += i
		if strings.HasPrefix(source[at:], "<!--") {
			end := strings.Index(source[at+4:], "-->")
			if end < 0 {
				return nil, false
			}
			at += 4 + end + 3
			continue
		}
		name := at + 1
		for name < len(source) && isTagByte(source[name]) {
			name++
		}
		img := lower[at+1:name] == "img"
		p := name
		for {
			for p < len(source) && isSpace(source[p]) {
				p++
			}
			if p >= len(source) {
				return nil, false
			}
			if source[p] == '>' || strings.HasPrefix(source[p:], "/>") {
				break
			}
			start := p
			for p < len(source) && !isSpace(source[p]) && source[p] != '=' && source[p] != '>' && !strings.HasPrefix(source[p:], "/>") {
				p++
			}
			attr := lower[start:p]
			for p < len(source) && isSpace(source[p]) {
				p++
			}
			if p >= len(source) || source[p] != '=' {
				continue
			}
			p++
			for p < len(source) && isSpace(source[p]) {
				p++
			}
			if p >= len(source) {
				return nil, false
			}
			var from, to int
			if q := source[p]; q == '"' || q == '\'' {
				end := strings.IndexByte(source[p+1:], q)
				if end < 0 {
					return nil, false
				}
				from, to = p+1, p+1+end
				p = to + 1
			} else {
				from = p
				for p < len(source) && !isSpace(source[p]) && source[p] != '>' {
					p++
				}
				to = p
			}
			if img && attr == "src" {
				out = append(out, [2]int{from, to})
			}
		}
		at = p + 1
	}
}

func isTagByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-'
}

func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' }

// repairPage publishes the page with its references to old moved to new,
// as the owner; the page must still be at revision with the swap's source.
func (s *Server) repairPage(ctx context.Context, id, revision string, digestWant [32]byte, old, new string, short bool) error {
	s.writer.Lock()
	defer s.writer.Unlock()
	defer s.pause(id)()
	v, err := s.owner.ReadToWrite(ctx, id)
	if err != nil {
		return err
	}
	source, html := v.Content["html"].(string)
	meta, _ := v.Content["meta"].(object)
	if v.Revision != revision || html && sha256.Sum256([]byte(source)) != digestWant {
		return objectchannel.ErrStale
	}
	if !html || meta["pageType"] == "blocks" {
		content, err := json.Marshal(v.Content)
		if err != nil {
			return err
		}
		if strings.Contains(string(content), attachmentScheme) {
			return objectchannel.ErrUnavailable
		}
		return nil
	}
	repaired, ok := repairReferences(source, old, new, short)
	if !ok {
		return objectchannel.ErrUnavailable
	}
	if repaired == source {
		return nil
	}
	pub, err := s.owner.PrepareContent(ctx, v, s.local, colabmodel.NewGeneratedID(), colabdecoder.ContentEdit{Source: repaired})
	if err != nil || pub == nil {
		return err
	}
	s.hub.Lock()
	defer s.hub.Unlock()
	data, accepted, err := s.owner.Commit(ctx, pub)
	if err != nil {
		return err
	}
	var out colabstore.Outcome
	if json.Unmarshal(data, &out) != nil {
		return colabstore.ErrInvalid
	}
	if out.Status != "committed" {
		return objectchannel.ErrStale
	}
	if accepted == colabstore.New {
		s.announce(ctx, pub)
	}
	return nil
}
