package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"sync"

	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

func isHostList(path []string) bool { return slices.Equal(path, []string{"host", "ls"}) }

type hostStatusRow struct {
	Host   string                             `json:"host"`
	Title  string                             `json:"title"`
	State  string                             `json:"state"`
	Status *driverprotocol.HostStatusResponse `json:"status"`
	Error  *string                            `json:"error"`
}

type hostStatusReport struct {
	Version int             `json:"version"`
	Hosts   []hostStatusRow `json:"hosts"`
}

func (r hostStatusReport) JSON() any                  { return r }
func (r hostStatusReport) HumanStream() output.Stream { return output.Stdout }
func (r hostStatusReport) ExitStatus() int            { return 0 }
func (r hostStatusReport) Human(w io.Writer) error {
	for _, row := range r.Hosts {
		var text string
		switch {
		case row.Error != nil:
			text = "not known (" + *row.Error + ")"
		case !row.Status.Installed:
			text = "not installed"
		case !row.Status.Running:
			text = "not running"
		default:
			text = "running"
		}
		if _, err := fmt.Fprintf(w, "%s (%s)  %s  %s\n", approvalText(row.Title), row.Host, row.State, text); err != nil {
			return err
		}
	}
	return nil
}

type statusQuery struct {
	name, title string
	read        func(context.Context) (string, driverprotocol.HostStatusResponse, error)
}

func (app application) listHostStatus(ctx context.Context, root home.Root) output.Report {
	probes, err := host.HostStatusProbes(root)
	if err != nil {
		_, failure := driverInventoryResult(nil, err)
		return failure
	}
	queries := []statusQuery{
		{"tmux", "tmux", app.tmuxStatus},
		{"pty", "Built-in terminal", func(context.Context) (string, driverprotocol.HostStatusResponse, error) {
			return "builtin", driverprotocol.HostStatusResponse{Installed: true, Running: true, Version: &Version, Sessions: []driverprotocol.HostStatusSession{}}, nil
		}},
	}
	for _, probe := range probes {
		queries = append(queries, statusQuery{probe.Name, probe.Title, func(ctx context.Context) (string, driverprotocol.HostStatusResponse, error) {
			return probe.Read(ctx, process.Runner{})
		}})
	}
	return queryHosts(ctx, queries)
}

func queryHosts(ctx context.Context, queries []statusQuery) hostStatusReport {
	rows := make([]hostStatusRow, len(queries))
	var group sync.WaitGroup
	for i, q := range queries {
		group.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, driverprotocol.OpHostStatus.Bounds().Deadline)
			defer cancel()
			state, status, err := q.read(ctx)
			row := hostStatusRow{Host: q.name, Title: q.title, State: state}
			if ctx.Err() != nil {
				err = errors.New("status query timed out or was cancelled")
			}
			if err != nil {
				row.Error = new(err.Error())
			} else {
				row.Status = &status
			}
			rows[i] = row
		})
	}
	group.Wait()
	return hostStatusReport{Version: 1, Hosts: rows}
}

func (app application) tmuxStatus(ctx context.Context) (string, driverprotocol.HostStatusResponse, error) {
	status := driverprotocol.HostStatusResponse{Sessions: []driverprotocol.HostStatusSession{}}
	lookup := app.tmux
	if lookup == nil {
		lookup = newTmuxClient
	}
	client, err := lookup()
	if errors.Is(err, exec.ErrNotFound) {
		return "builtin", status, nil
	}
	if err != nil {
		return "builtin", status, errors.New("could not locate tmux")
	}
	names, running, err := client.HostSessions(ctx, callerTmuxSocket(invoke.LookupEnv))
	if err != nil {
		return "builtin", status, errors.New("could not read tmux sessions")
	}
	status.Installed, status.Running = true, running
	for _, name := range names {
		if len(status.Sessions) == driverprotocol.StatusSessionsMax {
			status.Truncated = true
			break
		}
		status.Sessions = append(status.Sessions, driverprotocol.HostStatusSession{ID: name, Name: name})
	}
	return "builtin", status, nil
}
