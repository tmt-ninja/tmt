package serve

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/objectchannel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/spacestore"
	"github.com/tmt-ninja/tmt/go/internal/pagemodel"
)

type object = map[string]any

const local = "/.tmt/colab/local/"
const StopPath = local + "stop"
const ListPath = local + "page-list"
const releasePath = local + "serve-release"
const ManagementPath = "/.tmt/colab/management"
const protocol = "colab-sync-v2"

// mintBatchProtocol is offered by a browser that takes several read mints
// in one request, each answered as an indexed object result.
const mintBatchProtocol = "colab-sync-v2-mint-batch"

// mintBatch is how many reads one batch may mint.
const mintBatch = 16

// spaceFull refuses a page that the space has no room for. Nothing was written.
const spaceFull = "COLAB_SPACE_FULL"

// namedPagesPath reads the pages that an ID's start or a work number names.
const namedPagesPath = "/api/pages/named/"

// listWithPath reads the list for who opens the page with this ID, which an
// archived topic may have.
const listWithPath = "/api/pages/with/"

func strict(raw []byte, target any) error {
	return jsonv2.Unmarshal(raw, target, jsonv2.RejectUnknownMembers(true))
}
func encode(raw []byte) string { return base64.RawURLEncoding.EncodeToString(raw) }
func number(n uint64) string   { return strconv.FormatUint(n, 10) }
func reply(w http.ResponseWriter, status int, kind string, body []byte) {
	w.Header().Set("Content-Type", kind)
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	_, _ = w.Write(body)
}
func respond(w http.ResponseWriter, status int, data any) {
	raw, err := json.Marshal(data)
	if err != nil {
		status = 500
		raw = []byte(`{"code":"INVALID"}`)
	}
	reply(w, status, "application/json", raw)
}

// confirmation is the status of a read confirmation: 503 only for a check that
// could not finish, which Remote asks again.
func confirmation(err error) int {
	switch {
	case err == nil:
		return 204
	case errors.Is(err, objectchannel.ErrUnavailable):
		return 503
	}
	return 404
}

func deny(w http.ResponseWriter, status int) {
	code := map[int]string{400: "INVALID", 403: "DENIED", 404: "NOT FOUND", 409: "CONFLICT", 413: "CAPACITY", 503: "UNAVAILABLE"}[status]
	respond(w, status, object{"code": code})
}
func result(w http.ResponseWriter, data any, err error) {
	var coded codedError
	switch {
	case err == nil:
		respond(w, 200, data)
	case errors.Is(err, spacestore.ErrUnsigned):
		respond(w, 409, object{"code": "STOPPED"})
	case errors.As(err, &coded):
		respond(w, coded.status, object{"code": coded.code})
	case errors.Is(err, pageowner.ErrShared):
		respond(w, 409, object{"code": sharedCode})
	case errors.Is(err, pageowner.ErrTopic):
		respond(w, 409, object{"code": topicCode})
	case errors.Is(err, spacestore.ErrDenied):
		deny(w, 403)
	case errors.Is(err, spacestore.ErrConflict), errors.Is(err, spacestore.ErrStaleEpoch):
		deny(w, 409)
	case errors.Is(err, spacestore.ErrInvalid), errors.Is(err, pagemodel.ErrInvalid):
		deny(w, 400)
	case errors.Is(err, spacestore.ErrSpaceFull):
		respond(w, 409, object{"code": spaceFull})
	case errors.Is(err, spacestore.ErrCapacity):
		deny(w, 413)
	default:
		deny(w, 503)
	}
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", policy)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	name := r.URL.Path
	if r.Proto != "HTTP/1.1" || r.RequestURI != name || !strings.HasPrefix(name, "/") || strings.Contains(name, "//") || len(r.TransferEncoding) != 0 || r.ContentLength < 0 || r.Method != "GET" && r.Method != "POST" || r.Method == "GET" && r.ContentLength != 0 {
		deny(w, 400)
		return
	}
	for k, vs := range r.Header {
		if len(vs) != 1 && (strings.HasPrefix(k, "Tmt-") || k == "Origin" || strings.HasPrefix(k, "Sec-Websocket-")) {
			deny(w, 400)
			return
		}
	}
	if name == "/.tmt/remote/object-channel-v1" {
		s.objectChannel(w)
		return
	}
	if pair, ok := strings.CutPrefix(name, "/.tmt/objects/confirm/"); ok {
		id, proof, split := strings.Cut(pair, "/")
		client, _ := s.objects.Current()
		if !split || r.Method != "GET" || r.Header.Get("Upgrade") != "" || r.Header.Get("Tmt-Device-Context") != "" || !mountPath.MatchString(r.Header.Get("Tmt-Mount")) || client == nil {
			deny(w, 404)
			return
		}
		if status := confirmation(client.Confirm(r.Context(), id, proof)); status == 204 {
			w.WriteHeader(204)
		} else {
			deny(w, status)
		}
		return
	}
	if name == "/.tmt/remote/describe" {
		if r.Method != "GET" || r.Header.Get("Tmt-Describe") != "1" || !mountPath.MatchString(r.Header.Get("Tmt-Mount")) {
			deny(w, 400)
			return
		}
		respond(w, 200, navigation(r.Header.Get("Tmt-Describe-Features")))
		return
	}
	event := name == "/.tmt/remote/device-events"
	if event && (r.Method != "POST" || r.Header.Get("Tmt-Device-Event") != "1") {
		deny(w, 400)
		return
	}
	private := strings.HasPrefix(name, "/.tmt/")
	if private {
		for k := range r.Header {
			// Remote includes its mount on callbacks. Keep other private
			// routes local-only and never accept a browser device context here.
			if event && (k == "Tmt-Device-Event" || k == "Tmt-Mount" && mountPath.MatchString(r.Header.Get(k))) {
				continue
			}
			if strings.HasPrefix(k, "Tmt-") || k == "Origin" || k == "Upgrade" {
				deny(w, 403)
				return
			}
		}
		if r.Method != "POST" {
			deny(w, 400)
			return
		}
	}
	// Only static files use the display-only owner hint. Every data
	// endpoint below requires a complete Remote device context.
	if r.Method == "GET" && !private && name != "/sync" && !strings.HasPrefix(name, "/api/") && r.Header.Get("Upgrade") == "" {
		raw := r.Header.Get("Tmt-Device-Context")
		if s.isGuest(raw) {
			s.app.serveGuest(w, r)
			return
		}
		var hint struct {
			Owner bool    `json:"owner"`
			ID    *string `json:"deviceId"`
			Name  *string `json:"name"`
		}
		if raw != "" && (json.Unmarshal([]byte(raw), &hint) != nil || !hint.Owner || hint.ID == nil || hint.Name == nil) {
			deny(w, 400)
			return
		}
		s.app.serve(w, r, hint.Owner)
		return
	}
	if name == readerChallengePath || name == readerSessionPath {
		s.readerRequest(w, r, name)
		return
	}
	var device spacestore.DeviceContext
	if raw := r.Header.Get("Tmt-Device-Context"); raw != "" {
		if strict([]byte(raw), &device) != nil {
			deny(w, 403)
			return
		}
		if key, ok := device.GuestKey(); ok {
			s.guestRequest(w, r, device, key)
			return
		}
		if _, err := device.PageKey(); err != nil || device.RemoteOwner() && !remoteOwnerRoute(r.Method, name) {
			deny(w, 403)
			return
		}
	}
	if name == "/sync" {
		s.upgrade(w, r, device)
		return
	}
	if name == libraryIntakePath || name == libraryLookupPath {
		if r.Method != http.MethodPost || r.Header.Get("Upgrade") != "" {
			respond(w, 400, object{"code": "invalid-intake"})
			return
		}
		if !device.Owner {
			respond(w, 403, object{"code": "owner-required"})
			return
		}
		if r.ContentLength > 1024 {
			respond(w, 413, object{"code": "package-too-large"})
			return
		}
	}
	if r.Header.Get("Upgrade") != "" {
		deny(w, 400)
		return
	}
	if !private && !device.Owner {
		deny(w, 403)
		return
	}
	// Remote ends a revoked device's sessions. Refuse one here as well, also on
	// the reads below that answer before a device has registered.
	if !private {
		if err := s.owner.Store.RefuseRevoked(r.Context(), device.ID); err != nil {
			result(w, nil, err)
			return
		}
	}
	max := int64(64 << 10)
	switch name {
	case "/api/work-numbers":
		max = 192 << 10
	case ManagementPath:
		max = 4 << 20
	case local + "page-publish", commandEditPath:
		max = 9 << 20
	case AttachStagePath:
		max = 12 << 20
	}
	if r.ContentLength > max {
		deny(w, 413)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, max))
	if err != nil || !utf8.Valid(body) {
		deny(w, 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	if name == StopPath {
		if len(body) != 0 {
			deny(w, 400)
			return
		}
		respond(w, 200, object{"stopping": true, "door": s.door})
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		s.Stop()
		return
	}
	if r.Method == "POST" {
		if !s.admit() {
			deny(w, 503)
			return
		}
		defer s.admitted.Done()
	}
	if name == libraryIntakePath {
		if s.owner.Store.AdmitDevice(ctx, s.owner.Key, device, pagemodel.SpaceScopePage, 0) != nil {
			respond(w, 403, object{"code": "owner-required"})
			return
		}
		data, err := (libraryFetcher{designLibraryHTTP}).intakeBody(ctx, body)
		result(w, data, err)
		return
	}
	if name == libraryLookupPath {
		if s.owner.Store.AdmitDevice(ctx, s.owner.Key, device, pagemodel.SpaceScopePage, 0) != nil {
			respond(w, 403, object{"code": "owner-required"})
			return
		}
		select {
		case s.lookupSlot <- struct{}{}:
			defer func() { <-s.lookupSlot }()
		default:
			respond(w, 503, object{"code": "lookup-busy"})
			return
		}
		data, err := (libraryFetcher{designLibraryHTTP}).lookupBody(ctx, body)
		result(w, data, err)
		return
	}
	if event {
		s.deviceEvent(ctx, w, body)
		return
	}
	if name == browserTopicsPath && r.Method == "GET" {
		if !device.Owner {
			deny(w, 403)
			return
		}
		data, err := ArchivedTopics(ctx, s.owner, "")
		result(w, data, err)
		return
	}
	if name == "/api/templates" && r.Method == "GET" {
		select {
		case s.templateSlot <- struct{}{}:
			defer func() { <-s.templateSlot }()
		default:
			deny(w, 503)
			return
		}
		data, err := ListTemplates(ctx, s.root, s.exe)
		if err != nil {
			deny(w, 503)
			return
		}
		respond(w, 200, data)
		return
	}
	if name == "/api/serve-release" && r.Method == "GET" || name == releasePath {
		status := s.releaseInfo.status()
		if s.pageStoreStopped() {
			status["pageStoreStopped"] = true
		}
		if sharingBuilt {
			status["sharing"] = true
		}
		respond(w, 200, status)
		return
	}
	if name == "/api/session" && r.Method == "GET" {
		respond(w, 200, object{"deviceId": device.ID, "publicKey": device.PublicKey, "grantRevision": number(device.Revision), "name": device.Name})
		return
	}
	if name == "/api/work-numbers" && r.Method == "POST" {
		var req struct {
			Page   string   `json:"pageId"`
			Blocks []string `json:"blocks"`
		}
		if strict(body, &req) != nil {
			deny(w, 400)
			return
		}
		numbers, err := s.todoNumbers(ctx, req.Page, req.Blocks)
		result(w, object{"pageId": req.Page, "numbers": numbers}, err)
		return
	}
	if name == "/api/devices/register" && r.Method == "POST" {
		var req spacestore.Registration
		if strict(body, &req) != nil {
			deny(w, 400)
			return
		}
		raw, err := s.owner.Store.Register(ctx, s.owner.Key, device, req)
		result(w, json.RawMessage(raw), err)
		return
	}
	if after, ok := strings.CutPrefix(name, "/api/pages/after/"); ok && r.Method == "GET" {
		s.hold(ctx, w, device.ID, after)
		return
	}
	if selector, ok := strings.CutPrefix(name, namedPagesPath); ok && r.Method == "GET" {
		data, err := s.owner.Store.NamedPages(ctx, s.owner.Key, selector)
		result(w, data, err)
		return
	}
	if what, ok := strings.CutPrefix(name, boardPictureRead); ok && r.Method == "GET" {
		if !device.Owner {
			deny(w, 403)
			return
		}
		data, err := s.readPicture(ctx, device.ID, what)
		result(w, data, err)
		return
	}
	if selector, ok := strings.CutPrefix(name, namedTopicsPath); ok && r.Method == "GET" {
		data, err := s.namedTopics(ctx, selector)
		result(w, data, err)
		return
	}
	if id, bindings, ok := summaryDetailsPage(name); ok && r.Method == "GET" {
		data, err := s.summaryDetails(ctx, id, bindings)
		result(w, data, err)
		return
	}
	if open, ok := strings.CutPrefix(name, listWithPath); ok && r.Method == "GET" {
		data, err := s.listed(ctx, open)
		result(w, data, err)
		return
	}
	if name == "/api/pages" && r.Method == "GET" {
		data, err := s.listed(ctx, "")
		result(w, data, err)
		return
	}
	if r.Method == "POST" {
		switch name {
		case local + "storage", "/api/storage", local + "reclaim", "/api/storage/reclaim":
			s.storage(ctx, w, body, strings.HasSuffix(name, "/reclaim"), private, device)
			return
		case storedFilesPath:
			if !private {
				deny(w, 403)
				return
			}
			data, err := s.storedFiles(ctx, body)
			result(w, data, err)
			return
		}
	}
	if !private && s.owner.Store.AdmitDevice(ctx, s.owner.Key, device, pagemodel.SpaceScopePage, 0) != nil {
		deny(w, 403)
		return
	}
	switch r.Method + " " + name {
	case "POST " + BrowserManagementPath:
		if !device.Owner {
			deny(w, 403)
			return
		}
		s.browserManage(ctx, w, device, body)
	case "POST /api/work-facts":
		if !device.Owner {
			deny(w, 403)
			return
		}
		data, err := s.workFacts(ctx, device, body)
		result(w, data, err)
	case "POST /api/work-activity":
		data, err := s.workActivity(ctx, device, body)
		result(w, data, err)
	case "POST " + orderPath:
		var req OrderRequest
		if strict(body, &req) != nil {
			deny(w, 400)
			return
		}
		data, err := s.workOrder(ctx, req, true)
		if errors.Is(err, spacestore.ErrProjectNotFound) || errors.Is(err, spacestore.ErrWorkItemNotFound) {
			err = codedError{404, err.Error(), err}
		}
		result(w, data, err)
	case "POST " + projectSettingPath:
		var change ProjectSetting
		if strict(body, &change) != nil {
			deny(w, 400)
			return
		}
		err := s.setProject(ctx, change)
		if errors.Is(err, spacestore.ErrPrefixIssued) {
			err = codedError{409, err.Error(), err}
		}
		if errors.Is(err, spacestore.ErrProjectNotFound) {
			err = codedError{404, err.Error(), err}
		}
		result(w, change, err)
	case "POST " + ListPath:
		var req struct {
			Work bool `json:"work"`
		}
		if json.Unmarshal(body, &req) == nil && req.Work {
			data, err := s.listed(ctx, "")
			result(w, data, err)
			return
		}
		data, err := s.owner.Store.Catalog(ctx, s.owner.Key)
		result(w, data, err)
	case "POST " + ManagementPath:
		data, err := s.manage(ctx, body, "")
		result(w, data, err)
	case "POST " + SharingPath:
		data, err := s.sharingCommand(ctx, body)
		result(w, data, err)
	case "POST " + TopicsPath:
		data, err := s.topicRequest(ctx, body, "")
		result(w, data, err)
	case "POST " + browserTopicsPath:
		if !device.Owner {
			deny(w, 403)
			return
		}
		data, err := s.topicRequest(ctx, body, cmp.Or(device.Name, "the owner"))
		result(w, data, err)
	case "POST " + boardPicturePath:
		if !device.Owner {
			deny(w, 403)
			return
		}
		data, err := s.takePicture(device.ID, body)
		result(w, data, err)
	case "POST " + local + "page-publish":
		data, err := s.publish(ctx, body)
		result(w, data, err)
	case "POST " + commandLockPath:
		data, err := s.commandLock(ctx, body)
		result(w, data, err)
	case "POST " + commandEditPath:
		data, err := s.commandEdit(ctx, body)
		result(w, data, err)
	case "POST " + boardCommandPath:
		data, err := s.boardCommand(ctx, body)
		result(w, data, err)
	case "POST " + AttachStagePath:
		data, err := s.attachStage(ctx, body)
		result(w, data, err)
	case "POST " + AttachPath:
		data, err := s.attachRun(ctx, body)
		result(w, data, err)
	case "POST " + AttachPendingPath:
		data, err := s.attachPending(body)
		result(w, data, err)
	case "POST " + AttachCancelPath:
		data, err := s.attachCancel(ctx, body)
		result(w, data, err)
	case "POST " + boardExportPath:
		data, err := s.exportBoard(ctx, body)
		result(w, data, err)
	case "POST " + AttachReadPath:
		data, err := s.attachRead(ctx, body)
		result(w, data, err)
	case "POST " + filesRemovePath:
		var req struct {
			Version int    `json:"version"`
			Page    string `json:"page"`
		}
		if strict(body, &req) != nil || req.Version != 1 || !pagemodel.ValidGeneratedID(req.Page) {
			deny(w, 400)
			return
		}
		respond(w, 200, object{"storage": s.removePageFiles(ctx, req.Page)})
	case "POST " + reclaimPath:
		var req struct {
			Version int    `json:"version"`
			Page    string `json:"page"`
		}
		if strict(body, &req) != nil || req.Version != 1 {
			deny(w, 400)
			return
		}
		report, err := s.reclaim(ctx, req.Page)
		if errors.Is(err, page.ErrNoHistory) {
			err = codedError{409, page.ErrNoHistory.Error(), err}
		}
		result(w, report, err)
	case "POST " + backupPath:
		var req struct {
			Version int    `json:"version"`
			Folder  string `json:"folder"`
		}
		if strict(body, &req) != nil || req.Version != 1 {
			deny(w, 400)
			return
		}
		copied, err := s.copyStores(ctx, req.Folder)
		if err != nil {
			respond(w, 409, object{"message": err.Error()})
			return
		}
		respond(w, 200, copied)
	case "POST " + settlePath:
		var req struct {
			Version int    `json:"version"`
			Page    string `json:"page"`
		}
		if strict(body, &req) != nil || req.Version != 1 || req.Page != "" && !pagemodel.ValidGeneratedID(req.Page) {
			deny(w, 400)
			return
		}
		result(w, object{}, s.settle(ctx, req.Page))
	case "POST " + local + "page-compact":
		var req struct {
			Version int    `json:"version"`
			Page    string `json:"page"`
		}
		if strict(body, &req) != nil || req.Version != 1 || !pagemodel.ValidGeneratedID(req.Page) {
			deny(w, 400)
			return
		}
		s.writer.Lock()
		defer s.writer.Unlock()
		v, err := s.owner.ReadToWrite(ctx, req.Page)
		if err != nil {
			result(w, nil, err)
			return
		}
		s.hub.Lock()
		report, err := s.compactPage(ctx, v)
		s.hub.Unlock()
		result(w, report, err)
	default:
		deny(w, 404)
	}
}

func navigation(features string) object {
	out := object{"version": 1, "rail": object{"label": "Work", "icon": "file-text", "path": "/", "order": 100}, "menu": []object{{"id": "pages", "label": "All pages", "path": "/work/list"}}, "settings": []any{}, "entry": "/assets/colab-module.js"}
	for _, f := range strings.Split(features, ",") {
		switch strings.TrimSpace(f) {
		case "page":
			out["pageRoute"] = true
		case "home":
			out["homePage"] = "/"
		case "modules":
			out["modules"] = []object{{"id": "design", "rootAppFamily": "/design", "rail": object{"label": "Design", "icon": "palette", "path": "/design/", "order": 101}, "menu": []any{}, "settings": []any{}, "entry": "/assets/colab-module.js"}}
		}
	}
	return out
}
func (s *Server) hold(ctx context.Context, w http.ResponseWriter, device, after string) {
	if !pagemodel.ValidObjectID(after) {
		deny(w, 400)
		return
	}
	select {
	case s.holds <- struct{}{}:
		defer func() { <-s.holds }()
	default:
		deny(w, 413)
		return
	}
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		token, err := s.owner.Store.ListToken(ctx)
		if err != nil {
			result(w, nil, err)
			return
		}
		if token != after {
			// The change it waited for may be its own revocation.
			if err := s.owner.Store.RefuseRevoked(ctx, device); err != nil {
				result(w, nil, err)
				return
			}
			data, err := s.listed(ctx, "")
			result(w, data, err)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-s.closed:
			return
		case <-deadline.C:
			respond(w, 200, object{"unchanged": true, "listToken": token})
			return
		case <-tick.C:
		}
	}
}
