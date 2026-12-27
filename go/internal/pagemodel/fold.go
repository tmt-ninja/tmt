package colabmodel

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	json "encoding/json/v2"
	"slices"
	"strconv"
	"strings"
)

type PagePolicy struct {
	Epoch                                           uint64
	Link, Public, CurrentHistory, Archived, Deleted bool
	RetentionDays                                   *uint64
	RetentionSet                                    bool
	Baseline                                        *BaselineDescriptor
}

func (p PagePolicy) Writable() bool { return !p.Archived && !p.Deleted }
func (p *PagePolicy) apply(page string, s VerifiedStatement) error {
	switch v := s.Payload.(type) {
	case StatementEpochAdvance:
		if v.PageID == page {
			n, _ := Decimal(v.Epoch, false)
			if !p.Writable() || n != p.Epoch+1 {
				return ErrInvalid
			}
			p.Epoch = n
			if v.Baseline.Title != nil {
				title := *v.Baseline.Title
				v.Baseline.Title = &title
			}
			p.Baseline = &v.Baseline
		}
	case StatementPageShare:
		if v.PageID == page {
			n, _ := Decimal(v.Epoch, false)
			if p.Deleted || n != p.Epoch {
				return ErrInvalid
			}
			p.Link = v.Mode == "link"
			p.Public = v.Mode == "public"
		}
	case StatementPageHistory:
		if v.PageID == page {
			p.CurrentHistory = v.Mode == "current"
		}
	case StatementRetention:
		if v.PageID == page {
			p.RetentionSet = true
			p.RetentionDays = nil
			if string(v.Days) != "null" {
				var days uint64
				if json.Unmarshal(v.Days, &days) != nil {
					return ErrInvalid
				}
				p.RetentionDays = &days
			}
		}
	case StatementPage:
		if v.PageID == page {
			switch s.Header.Operation {
			case "page.archive":
				p.Archived = true
			case "page.unarchive":
				if !p.Archived || p.Deleted {
					return ErrInvalid
				}
				p.Archived = false
			case "page.delete":
				p.Deleted = true
			}
		}
	}
	return nil
}

type grant struct {
	revision        uint64
	hash, sign, enc [32]byte
	pages           []string
	role            string
	revoked         bool
}
type Authority struct {
	Space, Page string
	Head        StatementHead
	// PageHead is the last statement that can concern this page: any but one
	// confined to another page (statementPage). Creating another page or
	// changing its share mode leaves it; adding a link, a member or a device
	// revocation moves it, whatever page it was meant for. A reader that
	// missed only confined statements still agrees on it.
	PageHead   StatementHead
	Policy     PagePolicy
	policies   []policyFrom
	reductions []reduction
	seals      []VerifiedStatement
	issuers    map[[2]string][]grant
	ended      map[[2]string]bool
	revoked    map[string]VerifiedStatement
}

// policyFrom is the page's policy from one revision until the next entry's.
type policyFrom struct {
	revision uint64
	PagePolicy
}

// VerifiedLog separates space-wide chain verification from the page-specific
// policy fold. Its statements are private so one page cannot change another.
type VerifiedLog struct {
	space      string
	statements []VerifiedStatement
	// Which statements a page's fold reads, in order: those that can concern any
	// page, and those confined to one. A fold's cost does not grow with others.
	shared  []int
	own     map[string][]int
	deleted map[string]bool
}

func VerifyLog(space string, owner [32]byte, member OwnerMember, log [][]byte) (*VerifiedLog, error) {
	if len(log) == 0 {
		return nil, ErrInvalid
	}
	v := &VerifiedLog{space: space, statements: make([]VerifiedStatement, len(log)), own: map[string][]int{}, deleted: map[string]bool{}}
	var prior *StatementHead
	for i, raw := range log {
		e, err := ParseStatementJSON(raw)
		if err != nil {
			return nil, err
		}
		v.statements[i], err = e.VerifyNext(space, owner, prior)
		if err != nil {
			return nil, ErrInvalid
		}
		prior = &v.statements[i].Head
		if page := statementPage(v.statements[i].Payload); page == "" {
			v.shared = append(v.shared, i)
		} else {
			v.own[page] = append(v.own[page], i)
			if v.statements[i].Header.Operation == "page.delete" {
				v.deleted[page] = true
			}
		}
	}
	if prior.OwnerMember != member {
		return nil, ErrInvalid
	}
	return v, nil
}

// MatchesHashes checks the ordered storage index against the verified chain.
func (v *VerifiedLog) MatchesHashes(hashes [][32]byte) bool {
	if len(hashes) != len(v.statements) {
		return false
	}
	for i, h := range hashes {
		if v.statements[i].Head.Hash != h {
			return false
		}
	}
	return true
}

func (v *VerifiedLog) Head() StatementHead {
	return v.statements[len(v.statements)-1].Head
}

func (v *VerifiedLog) Fold(page string) (*Authority, error) {
	if v == nil || len(v.statements) == 0 || !ValidGeneratedID(page) {
		return nil, ErrInvalid
	}
	days := uint64(30)
	a := &Authority{Space: v.space, Page: page, Policy: PagePolicy{Epoch: 1, RetentionDays: &days}, issuers: map[[2]string][]grant{}, revoked: map[string]VerifiedStatement{}, Head: v.Head()}
	a.policies = []policyFrom{{1, a.Policy}}
	shared, own := v.shared, v.own[page]
	for len(shared)+len(own) > 0 {
		next := &shared
		if len(shared) == 0 || len(own) > 0 && own[0] < shared[0] {
			next = &own
		}
		s := v.statements[(*next)[0]]
		*next = (*next)[1:]
		if a.Policy.apply(page, s) != nil || a.enroll(s) != nil {
			return nil, ErrInvalid
		}
		a.PageHead = s.Head
		if next == &own {
			a.policies = append(a.policies, policyFrom{s.Head.Revision, a.Policy})
		}
	}
	return a, nil
}

// WasArchived reports whether the page was archived at any time.
func (a *Authority) WasArchived() bool {
	return slices.ContainsFunc(a.policies, func(p policyFrom) bool { return p.Archived })
}

// policyAt is the page's policy once the statement at a revision has applied.
func (a *Authority) policyAt(revision uint64) PagePolicy {
	i := len(a.policies) - 1
	for i > 0 && a.policies[i].revision > revision {
		i--
	}
	return a.policies[i].PagePolicy
}

// Only a statement confined to one other page can be unrelated.
// Membership, device and link changes always require fresh admission.
func statementPage(payload any) string {
	switch p := payload.(type) {
	case StatementEpochAdvance:
		return p.PageID
	case StatementPageShare:
		return p.PageID
	case StatementPageHistory:
		return p.PageID
	case StatementRetention:
		return p.PageID
	case StatementPage:
		return p.PageID
	default:
		return ""
	}
}

// UnrelatedSince matches the bounded append window. The verified
// chain is contiguous, so the last relevant revision covers every gap.
func (a *Authority) UnrelatedSince(cited uint64) bool {
	return cited > 0 && cited <= a.Head.Revision && a.Head.Revision-cited <= 256 && cited >= a.PageHead.Revision
}

// Citation is the head a writer seals under: the page head, or the log head
// when the page head is outside the append window.
func (a *Authority) Citation() PublicationHead {
	if a.UnrelatedSince(a.PageHead.Revision) {
		return publicationHead(a.PageHead)
	}
	return a.PublicationHead()
}

func (a *Authority) enroll(s VerifiedStatement) error {
	if err := a.retainCut(s); err != nil {
		return err
	}
	add := func(kind, id, role, sign, enc string, raw []byte) error {
		k := [2]string{kind, id}
		var pages []string
		if len(a.issuers[k]) > 0 || json.Unmarshal(raw, &pages) != nil {
			return ErrInvalid
		}
		key, err := payloadKey(sign)
		if err != nil {
			return err
		}
		encryption, err := payloadKey(enc)
		if err != nil {
			return err
		}
		a.issuers[k] = []grant{{s.Head.Revision, s.Head.Hash, key, encryption, pages, role, false}}
		return nil
	}
	change := func(kind, id, role string) error {
		k := [2]string{kind, id}
		history := a.issuers[k]
		if len(history) == 0 {
			return ErrInvalid
		}
		g := history[len(history)-1]
		g.revision = s.Head.Revision
		g.role = role
		g.revoked = g.revoked || role == ""
		a.issuers[k] = append(history, g)
		return nil
	}
	switch p := s.Payload.(type) {
	case StatementMemberAdd:
		return add("member", p.MemberID, p.Role, p.SignKey, p.EncKey, p.Pages)
	case StatementLinkAdd:
		return add("link", p.LinkID, p.Role, p.LinkSignKey, p.LinkEncKey, p.Pages)
	case StatementBridgeAdd:
		return add("bridge", p.MachineID, "", p.MachineSignKey, p.EncKey, p.Pages)
	case StatementMemberRole:
		return change("member", p.MemberID, p.Role)
	case StatementMemberRemove:
		return change("member", p.MemberID, "")
	case StatementLinkRemove:
		return change("link", p.LinkID, "")
	case StatementDeviceRevoke:
		a.revoked[p.DeviceID] = s
	}
	return nil
}

// Writer checks authority at the signed revision. Current admission additionally
// checks expiry at the caller's trusted clock.
func (a *Authority) Writer(chain *CertificateChain, device, namespace string, rev uint64, now *uint64) (Certificate, error) {
	if chain == nil || rev == 0 || rev > a.Head.Revision || !validNamespace(namespace) {
		return Certificate{}, ErrInvalid
	}
	cert, err := chain.Certificate()
	issued, ok := Decimal(cert.MembershipRevision, false)
	if err != nil || !ok || issued > rev || cert.Space != a.Space || cert.DeviceID != device || now != nil && (rev != a.Head.Revision || *now < cert.IssuedAt || *now >= cert.ExpiresAt) {
		return Certificate{}, ErrInvalid
	}
	if now != nil && (a.ended[[2]string{"device", device}] || a.ended[[2]string{cert.IssuerKind, cert.IssuerID}]) {
		return Certificate{}, ErrInvalid
	}
	if r, ok := a.revoked[device]; ok && r.Head.Revision <= rev {
		return Certificate{}, ErrInvalid
	}
	history := a.issuers[[2]string{cert.IssuerKind, cert.IssuerID}]
	if len(history) == 0 || history[0].revision > issued {
		return Certificate{}, ErrInvalid
	}
	g := history[0]
	for _, h := range history[1:] {
		if h.revision > rev {
			break
		}
		g = h
	}
	policy := a.policyAt(rev)
	owner := cert.IssuerKind == "member" && cert.IssuerID == a.Head.OwnerMember.ID
	if !policy.Writable() || g.revoked || !owner && !slices.Contains(g.pages, a.Page) || cert.IssuerKind == "link" && !policy.Link || g.role != "editor" && !(namespace == "own" && g.role == "commenter") || chain.Verify(g.hash, cert, g.sign) != nil {
		return Certificate{}, ErrInvalid
	}
	return cert, nil
}

// End refuses a removed device or link from now on, also while the log does not
// say so yet. What it wrote before stays readable.
func (a *Authority) End(kind, id string) {
	if a.ended == nil {
		a.ended = map[[2]string]bool{}
	}
	a.ended[[2]string{kind, id}] = true
}

// RevokedDevice reports a revocation in the verified current owner log.
func (a *Authority) RevokedDevice(device string) bool {
	_, ok := a.revoked[device]
	return ok
}

func (a *Authority) AdmitFold(device string, hash [32]byte) bool {
	revoke, ok := a.revoked[device]
	return !ok || revoke.Payload.(StatementDeviceRevoke).ListsFold(hash)
}

func IssueCertificate(c Certificate, issuerHash, seed [32]byte) (*CertificateChain, error) {
	raw, err := c.Encode()
	if err != nil {
		return nil, err
	}
	key := ed25519.NewKeyFromSeed(seed[:])
	defer clear(key)
	return &CertificateChain{issuerHash, raw, [64]byte(ed25519.Sign(key, raw))}, nil
}

func (a *Authority) PublicationHead() PublicationHead {
	return publicationHead(a.Head)
}

func publicationHead(h StatementHead) PublicationHead {
	return PublicationHead{strconv.FormatUint(h.Revision, 10), hex.EncodeToString(h.Hash[:])}
}

// RetainedPolicy selects the signed page policy before the next epoch.
// The current head, writer reductions and revocations still govern reads.
func (a *Authority) RetainedPolicy(epoch uint64) (PagePolicy, error) {
	if epoch > 0 && epoch < a.Policy.Epoch && !a.Policy.Deleted && !a.Policy.CurrentHistory {
		for i := len(a.policies) - 1; i >= 0; i-- {
			if a.policies[i].Epoch == epoch {
				return a.policies[i].PagePolicy, nil
			}
		}
	}
	return PagePolicy{}, ErrInvalid
}

func (a *Authority) Revision(cuts []StreamCut) (string, error) {
	epoch := strconv.FormatUint(a.Policy.Epoch, 10)
	// The client and Rust hash these JSON bytes in insertion order.
	type item struct {
		Page      string `json:"pageId"`
		Epoch     string `json:"epoch"`
		Namespace string `json:"namespace"`
		Cut       string `json:"cut"`
	}
	list := make([]item, 0, len(cuts))
	for _, cut := range cuts {
		raw, err := cut.Encode()
		if err != nil {
			return "", err
		}
		list = append(list, item{Page: a.Page, Epoch: epoch, Namespace: cut.Namespace, Cut: binaryEncoding.EncodeToString(raw)})
	}
	raw, err := json.Marshal(list)
	if err != nil {
		return "", err
	}
	input, err := frame([]byte("tmt-colab-page-revision-v1"), []byte(a.Space), []byte(a.Page), []byte(strconv.FormatUint(a.PageHead.Revision, 10)), a.PageHead.Hash[:], []byte(epoch), raw)
	if err != nil {
		return "", err
	}
	h := sha256.Sum256(input)
	return "v1:" + hex.EncodeToString(h[:]), nil
}

func (a *Authority) EpochTargets(devices map[string]*CertificateChain, now uint64) (map[[2]string][32]byte, error) {
	targets := map[[2]string][32]byte{}
	for k, history := range a.issuers {
		g := history[len(history)-1]
		if !g.revoked && !a.ended[k] && a.Policy.Writable() && (k[0] == "member" && k[1] == a.Head.OwnerMember.ID || slices.Contains(g.pages, a.Page)) && (k[0] != "link" || a.Policy.Link) {
			targets[k] = g.enc
		}
	}
	for id, chain := range devices {
		cert, err := chain.Certificate()
		if err != nil {
			return nil, err
		}
		issuer := [2]string{cert.IssuerKind, cert.IssuerID}
		if _, ok := targets[issuer]; !ok || now < cert.IssuedAt || now >= cert.ExpiresAt {
			continue
		}
		if _, ok := a.revoked[id]; ok || a.ended[[2]string{"device", id}] {
			continue
		}
		g := a.issuers[issuer][0]
		revision, _ := Decimal(cert.MembershipRevision, false)
		if cert.Space != a.Space || cert.DeviceID != id || revision < g.revision || revision > a.Head.Revision || chain.Verify(g.hash, cert, g.sign) != nil {
			return nil, ErrInvalid
		}
		targets[[2]string{"device", id}] = cert.EncryptionKey
	}
	if len(targets) > 512 {
		return nil, ErrInvalid
	}
	return targets, nil
}

type reduction struct {
	revision uint64
	kind, id string
	cuts     []StatementCut
}

func (a *Authority) retainCut(s VerifiedStatement) error {
	var raw []byte
	r := reduction{revision: s.Head.Revision}
	switch p := s.Payload.(type) {
	case StatementMemberRole:
		history := a.issuers[[2]string{"member", p.MemberID}]
		roles := []string{"viewer", "commenter", "editor"}
		if len(history) == 0 || slices.Index(roles, p.Role) >= slices.Index(roles, history[len(history)-1].role) {
			return nil
		}
		r.kind, r.id, raw = "member", p.MemberID, p.Cuts
	case StatementMemberRemove:
		r.kind, r.id, raw = "member", p.MemberID, p.Cuts
	case StatementLinkRemove:
		r.kind, r.id, raw = "link", p.LinkID, p.Cuts
	case StatementDeviceRevoke:
		r.kind, r.id, raw = "device", p.DeviceID, p.Cuts
	case StatementEpochAdvance:
		if p.PageID == a.Page {
			a.seals = append(a.seals, s)
		}
		return nil
	default:
		return nil
	}
	var err error
	r.cuts, err = decodeStatementCuts(raw)
	if err != nil {
		return err
	}
	a.reductions = append(a.reductions, r)
	return nil
}
func findCut(cuts []StatementCut, c ObjectContext, stream string) (StreamCut, bool) {
	for _, row := range cuts {
		if row.PageID != c.Page || row.Namespace != c.Namespace || row.Epoch != c.Epoch {
			continue
		}
		raw, err := decodeBinary(row.Cut, 1024)
		if err != nil {
			return StreamCut{}, false
		}
		cut, err := DecodeStreamCut(raw)
		if err == nil && cut.StreamID == stream {
			return cut, true
		}
	}
	return StreamCut{}, false
}

// AdmitsPrefix prevents a former writer from backdating a new object. A
// reduction must bind the prefix itself or follow an epoch seal that does.
func (a *Authority) AdmitsPrefix(cert Certificate, h ObjectHeader, hash [32]byte, revision uint64) bool {
	c := h.Context
	if revision == 0 || revision > a.Head.Revision || c.Epoch != strconv.FormatUint(a.policyAt(revision).Epoch, 10) {
		return false
	}
	seq, _ := Decimal(c.StreamSeq, false)
	for _, r := range a.reductions {
		if r.revision <= revision || !(r.kind == "device" && r.id == cert.DeviceID || r.kind == cert.IssuerKind && r.id == cert.IssuerID) {
			continue
		}
		cut, ok := findCut(r.cuts, c, cert.DeviceID)
		if !ok {
			for _, seal := range a.seals {
				if seal.Head.Revision <= revision || seal.Head.Revision >= r.revision {
					continue
				}
				advance := seal.Payload.(StatementEpochAdvance)
				epoch, _ := Decimal(advance.Epoch, false)
				if epoch != a.policyAt(revision).Epoch+1 {
					continue
				}
				cut, ok = findCut(advance.Cuts, c, cert.DeviceID)
				break
			}
		}
		if !ok {
			return false
		}
		tail, _ := Decimal(cut.TailHeadSeq, true)
		if seq > tail {
			return false
		}
		switch c.Kind {
		case "checkpoint":
			if cut.CheckpointSeq != c.StreamSeq || cut.CheckpointHash == nil || *cut.CheckpointHash != hash {
				return false
			}
		case "fold":
			if seq == tail && cut.TailHeadHash != c.PrevHash {
				return false
			}
		default:
			if seq == tail && cut.TailHeadHash != hash {
				return false
			}
		}
	}
	return true
}

// PagePrincipal exposes the page's explicit grants without signing or encryption keys.
type PagePrincipal struct {
	ID      string   `json:"id"`
	Role    string   `json:"role"`
	Pages   []string `json:"pages"`
	Revoked bool     `json:"revoked"`
}

func (a *Authority) PagePrincipals(kind string) []PagePrincipal {
	out := []PagePrincipal{}
	for k, history := range a.issuers {
		if k[0] != kind {
			continue
		}
		g := history[len(history)-1]
		if slices.Contains(g.pages, a.Page) {
			// Revocation clears the live role. Inspection still identifies
			// the last role the owner assigned to this principal.
			role := g.role
			for i := len(history) - 2; g.revoked && role == "" && i >= 0; i-- {
				role = history[i].role
			}
			out = append(out, PagePrincipal{k[1], role, slices.Clone(g.pages), g.revoked || a.ended[k]})
		}
	}
	slices.SortFunc(out, func(a, b PagePrincipal) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// Principal is one grant's current state in the verified owner log.
type Principal struct {
	Revision        uint64
	Hash, Sign, Enc [32]byte
	Pages           []string
	Role            string
	Revoked         bool
}

// Principal returns the grant enrolled as kind and ID, with its introducing
// statement revision and hash.
func (a *Authority) Principal(kind, id string) (Principal, bool) {
	history := a.issuers[[2]string{kind, id}]
	if len(history) == 0 {
		return Principal{}, false
	}
	g := history[len(history)-1]
	return Principal{history[0].revision, history[0].hash, g.sign, g.enc, slices.Clone(g.pages), g.role, g.revoked || a.ended[[2]string{kind, id}]}, true
}

// LinkReader verifies a link device chain for reading this page now: the link
// is live and lists the page, the page is shared by link or publicly, and the
// chain is the link's certification at its introducing statement.
func (a *Authority) LinkReader(chain *CertificateChain, now uint64) (Certificate, Principal, error) {
	if chain == nil || a.Policy.Deleted || !a.Policy.Link && !a.Policy.Public {
		return Certificate{}, Principal{}, ErrInvalid
	}
	cert, err := chain.Certificate()
	if err != nil || cert.Space != a.Space || cert.IssuerKind != "link" || now < cert.IssuedAt || now >= cert.ExpiresAt || a.RevokedDevice(cert.DeviceID) || a.ended[[2]string{"device", cert.DeviceID}] {
		return Certificate{}, Principal{}, ErrInvalid
	}
	p, ok := a.Principal("link", cert.IssuerID)
	issued, valid := Decimal(cert.MembershipRevision, false)
	if !ok || !valid || p.Revoked || issued != p.Revision || !slices.Contains(p.Pages, a.Page) || chain.Verify(p.Hash, cert, p.Sign) != nil {
		return Certificate{}, Principal{}, ErrInvalid
	}
	return cert, p, nil
}

// Deletion identifies a tombstone by its signed position in the owner log.
type Deletion struct {
	PageID   string `json:"pageId"`
	Revision string `json:"revision"`
}

// Deleted reports whether the owner's signed log deletes a page. A nil log has
// no statements.
func (v *VerifiedLog) Deleted(page string) bool { return v != nil && v.deleted[page] }

// Deletions are the deletions after a revision, in log order. It stops one past
// the limit, so that a caller knows of more.
func (v *VerifiedLog) Deletions(after uint64, limit int) []Deletion {
	var result []Deletion
	for i := int(min(after, uint64(len(v.statements)))); i < len(v.statements) && len(result) <= limit; i++ {
		s := v.statements[i]
		if p, ok := s.Payload.(StatementPage); ok && s.Header.Operation == "page.delete" {
			result = append(result, Deletion{p.PageID, strconv.FormatUint(s.Head.Revision, 10)})
		}
	}
	return result
}
