package rex

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// Rex has no place for a marker on a pane, so the driver keeps them in one
// file of its state directory. A row counts only for the exact process it was
// written for: Rex brings pane IDs back after a restart with new processes.
const (
	marksFile  = "markers.json"
	marksLock  = "markers.lock"
	marksLimit = 4 * 1024 * 1024
)

type processStart struct {
	Seconds uint64 `json:"seconds"`
	Micros  uint32 `json:"micros"`
	Precise bool   `json:"precise"`
	Ticks   uint64 `json:"ticks"`
}

type mark struct {
	Server string                 `json:"server"`
	Block  string                 `json:"block"`
	PID    uint64                 `json:"pid"`
	Start  processStart           `json:"start"`
	Opened bool                   `json:"openedByTmt"`
	Marker *driverprotocol.Marker `json:"marker"`
}

type marks []mark

type marksDocument struct {
	Version int    `json:"version"`
	Panes   *marks `json:"panes"`
}

var errDamagedMarks = errors.New("the marker file is damaged")

func unreadableMarks(dir string, err error) *failure {
	path := filepath.Join(dir, marksFile)
	if errors.Is(err, errDamagedMarks) {
		return fail(driverprotocol.ErrorUnavailable, "the marker file "+path+" is damaged; delete it, exit the agents in Rex, then resume them")
	}
	return fail(driverprotocol.ErrorUnavailable, "the marker file "+path+" could not be read")
}

func startOf(pid uint64) (processStart, bool) {
	starts, ok := sys.ReadProcessStarts(context.Background(), []int{int(pid)})
	if !ok || len(starts) != 1 {
		return processStart{}, false
	}
	seen := starts[0]
	return processStart{Seconds: seen.Seconds, Micros: seen.Micros, Precise: seen.Precise, Ticks: seen.Ticks}, true
}

func (s processStart) native() sys.ProcessStart {
	return sys.ProcessStart{Seconds: s.Seconds, Micros: s.Micros, Precise: s.Precise, Ticks: s.Ticks}
}

func (s processStart) same(other processStart) bool {
	return s.native().SameStart(other.native())
}

func openMarksDir(dir string) (*os.Root, *os.File, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, nil, err
	}
	handle, err := root.Open(".")
	if err != nil {
		_ = root.Close()
		return nil, nil, err
	}
	return root, handle, nil
}

// readMarks returns no marks only for a missing directory or file. Core would
// read a missing marker as a pane that is no longer bound, so anything it
// cannot read is an error.
func readMarks(dir string) (marks, *failure) {
	if dir == "" {
		return nil, nil
	}
	root, handle, err := openMarksDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, unreadableMarks(dir, err)
	}
	defer root.Close()
	defer handle.Close()
	rows, err := readMarksAt(handle)
	if err != nil {
		return nil, unreadableMarks(dir, err)
	}
	return rows, nil
}

func readMarksAt(handle *os.File) (marks, error) {
	file, err := sys.OpenEntryNoFollow(handle, marksFile, os.O_RDONLY, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errDamagedMarks
	}
	data, err := io.ReadAll(io.LimitReader(file, marksLimit+1))
	if err != nil {
		return nil, err
	}
	if len(data) > marksLimit || !json.Valid(data) {
		return nil, errDamagedMarks
	}
	decode := json.NewDecoder(bytes.NewReader(data))
	decode.DisallowUnknownFields()
	var document marksDocument
	if decode.Decode(&document) != nil || document.Version != 1 || document.Panes == nil {
		return nil, errDamagedMarks
	}
	for _, row := range *document.Panes {
		_, block := paneID(row.Block)
		if !block || row.Server == "" || !validPID(row.PID) || row.Start == (processStart{}) ||
			row.Marker == nil && !row.Opened || row.Marker != nil && row.Marker.BindingID == "" {
			return nil, errDamagedMarks
		}
	}
	return *document.Panes, nil
}

// of finds the row of one live pane process.
func (rows marks) of(server, block string, pid uint64) (*mark, *failure) {
	for i := range rows {
		row := &rows[i]
		if row.Server != server || row.Block != block || row.PID != pid {
			continue
		}
		start, ok := startOf(pid)
		if !ok {
			return nil, fail(driverprotocol.ErrorUnavailable, "a pane's process could not be checked")
		}
		if row.Start.same(start) {
			return row, nil
		}
	}
	return nil, nil
}

// ended reports a row that can never match again.
func (m mark) ended() bool {
	if sys.ProcessGone(int(m.PID)) {
		return true
	}
	start, ok := startOf(m.PID)
	return ok && !m.Start.same(start)
}

// updateMarks replaces the file under the lock. change returns the new rows,
// or false to keep the file as it is.
func updateMarks(dir string, until time.Time, change func(marks) (marks, bool, *failure)) *failure {
	if dir == "" {
		return fail(driverprotocol.ErrorFailed, "tmt gave the Rex driver no state directory")
	}
	root, handle, err := openMarksDir(dir)
	if err != nil {
		return fail(driverprotocol.ErrorFailed, "the state directory "+dir+" could not be opened")
	}
	defer root.Close()
	defer handle.Close()
	lock, err := sys.OpenEntryNoFollow(handle, marksLock, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return unreadableMarks(dir, err)
	}
	defer lock.Close()
	for {
		locked, err := sys.TryLockExclusive(lock)
		if err != nil {
			return unreadableMarks(dir, err)
		}
		if locked {
			break
		}
		if time.Until(until) <= 0 {
			return fail(driverprotocol.ErrorUnavailable, "another Rex driver call holds the marker file")
		}
		time.Sleep(5 * time.Millisecond)
	}
	rows, err := readMarksAt(handle)
	if err != nil {
		refused := unreadableMarks(dir, err)
		if errors.Is(err, errDamagedMarks) {
			refused.Code = driverprotocol.ErrorFailed
		}
		return refused
	}
	rows, changed, refused := change(rows)
	if refused != nil || !changed {
		return refused
	}
	rows = slices.DeleteFunc(rows, mark.ended)
	if rows == nil {
		rows = marks{}
	}
	data, err := json.Marshal(marksDocument{Version: 1, Panes: &rows})
	if err != nil || len(data) > marksLimit {
		return fail(driverprotocol.ErrorFailed, "the marker file has no room for another pane")
	}
	if writeMarks(root, data) != nil {
		return fail(driverprotocol.ErrorFailed, "the marker file "+filepath.Join(dir, marksFile)+" could not be written")
	}
	return nil
}

func writeMarks(root *os.Root, data []byte) error {
	stage := "." + marksFile + "." + rand.Text() + ".tmp"
	file, err := root.OpenFile(stage, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(stage)
	_, err = file.Write(data)
	if err == nil {
		err = file.Sync()
	}
	if err = errors.Join(err, file.Close()); err != nil {
		return err
	}
	return root.Rename(stage, marksFile)
}

// livePane reads the process a block runs now, or false when it has none.
func (d *driver) livePane(socket, block string, until time.Time) (server string, pid uint64, found bool, _ *failure) {
	seen, err := d.snapshot(socket, &[]string{block}, until)
	if err != nil {
		return "", 0, false, err
	}
	for _, row := range seen.Blocks {
		if row.ID != block {
			continue
		}
		pane, err := row.pane()
		if err != nil {
			return "", 0, false, err
		}
		if pane == nil {
			break
		}
		if seen.Status.InstanceID == "" {
			return "", 0, false, fail(driverprotocol.ErrorFailed, "Rex did not report its server")
		}
		return seen.Status.InstanceID, pane.PanePID, true, nil
	}
	return "", 0, false, nil
}

func (d *driver) Publish(request driverprotocol.Request[driverprotocol.PublishRequest]) *failure {
	until := deadline(request.DeadlineMs)
	body := request.Body
	block, err := d.block(body.Socket, body.PaneID)
	if err != nil {
		return err
	}
	server, pid, found, err := d.livePane(body.Socket, block, until)
	if err != nil {
		return err
	}
	if !found || pid != body.PanePID {
		return fail(driverprotocol.ErrorNotFound, "the pane is gone")
	}
	start, ok := startOf(pid)
	if !ok {
		return fail(driverprotocol.ErrorFailed, "the pane's process could not be checked")
	}
	opened := openedByTemplate(pid)
	return updateMarks(request.StateDir, until, func(rows marks) (marks, bool, *failure) {
		current, err := rows.of(server, block, pid)
		if err != nil {
			return nil, false, err
		}
		if want := body.ExpectedBindingID; want != nil {
			bound := ""
			if current != nil && current.Marker != nil {
				bound = current.Marker.BindingID
			}
			if bound != *want && bound != body.Marker.BindingID {
				return nil, false, fail(driverprotocol.ErrorRefused, "the pane carries another marker")
			}
		}
		opened = opened || current != nil && current.Opened
		rows = slices.DeleteFunc(rows, func(row mark) bool { return row.Block == block && row.Server == server })
		return append(rows, mark{Server: server, Block: block, PID: pid, Start: start, Opened: opened, Marker: &body.Marker}), true, nil
	})
}

func (d *driver) Clear(request driverprotocol.Request[driverprotocol.ClearRequest]) (reply driverprotocol.ClearResponse, _ *failure) {
	until := deadline(request.DeadlineMs)
	body := request.Body
	block, err := d.block(body.Socket, body.PaneID)
	if err != nil {
		if err.Code == driverprotocol.ErrorNotFound {
			return reply, nil
		}
		return reply, err
	}
	if request.StateDir == "" {
		return reply, nil
	}
	server, pid, found, err := d.livePane(body.Socket, block, until)
	if err != nil || !found {
		return reply, err
	}
	err = updateMarks(request.StateDir, until, func(rows marks) (marks, bool, *failure) {
		current, err := rows.of(server, block, pid)
		if err != nil || current == nil || current.Marker == nil || current.Marker.BindingID != body.BindingID {
			return nil, false, err
		}
		reply.Cleared = true
		// That tmt opened the pane outlives the binding: a later stop --close needs it.
		current.Marker = nil
		return slices.DeleteFunc(rows, func(row mark) bool { return row.Marker == nil && !row.Opened }), true, nil
	})
	if err != nil {
		reply.Cleared = false
	}
	return reply, err
}

func (d *driver) Close(request driverprotocol.Request[driverprotocol.CloseRequest]) *failure {
	until := deadline(request.DeadlineMs)
	block, err := d.block(request.Body.Socket, request.Body.PaneID)
	if err != nil {
		return err
	}
	if request.StateDir == "" {
		return fail(driverprotocol.ErrorFailed, "tmt gave the Rex driver no state directory")
	}
	_, err = call[struct{}](d, request.Body.Socket, until, scriptRequest{Op: "close", Block: block, PID: request.Body.PanePID})
	return err
}
