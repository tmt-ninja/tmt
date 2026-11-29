package cli

import (
	"io"
	"os"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

type upgradeProgress struct {
	mu       sync.Mutex
	writer   io.Writer
	terminal clistyle.Terminal
	view     *clistyle.Progress
	now      func() time.Time
	animate  bool
	stop     chan struct{}
	stopped  chan struct{}
	hidden   bool
	failed   bool

	step      clistyle.Step
	transfer  clistyle.Transfer
	started   time.Time
	lastDraw  time.Time
	lastFrame uint
}

func newUpgradeProgress(writer io.Writer, json bool) *upgradeProgress {
	if json {
		return nil
	}
	stream, _ := writer.(*os.File)
	interaction := clistyle.DetectInteraction(false, nil, stream, nil)
	live := interaction.Stdout && !interaction.Dumb
	terminal := outputTerminal(writer)
	return &upgradeProgress{
		writer: writer, terminal: terminal, now: time.Now,
		animate: live && terminal.Depth != clistyle.NoColor,
		view:    clistyle.NewProgress("Upgrading "+flavor.Binary, live),
	}
}

func (p *upgradeProgress) observe(event release.NativeProgress) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	var update clistyle.StepProgress
	switch event.Kind {
	case "selected":
		p.view.SetTitle("Upgrading " + flavor.Binary + " " + event.Version)
		p.started = now
		p.transfer = clistyle.Transfer{TotalBytes: event.ArchiveBytes}
		update = clistyle.StepProgress{Step: clistyle.StepDownload, State: clistyle.ProgressRunning, Transfer: &p.transfer}
	case "download":
		p.transfer.ReceivedBytes = event.ReceivedBytes
		p.transfer.Elapsed = now.Sub(p.started)
		if event.TotalBytes != nil {
			p.transfer.TotalBytes = *event.TotalBytes
		}
		update = clistyle.StepProgress{Step: clistyle.StepDownload, State: clistyle.ProgressRunning, Transfer: &p.transfer}
	case "downloaded":
		update = clistyle.StepProgress{Step: clistyle.StepDownload, State: clistyle.ProgressDone, Transfer: &p.transfer}
	case "verifying":
		update = clistyle.StepProgress{Step: clistyle.StepVerify, State: clistyle.ProgressRunning, Detail: "checking release record and archive"}
	case "verified":
		update = clistyle.StepProgress{Step: clistyle.StepVerify, State: clistyle.ProgressDone, Detail: "checksum matches the release record; archive checked"}
	case "activating":
		update = clistyle.StepProgress{Step: clistyle.StepActivate, State: clistyle.ProgressRunning, Detail: "publishing verified release"}
	case "activated":
		update = clistyle.StepProgress{Step: clistyle.StepActivate, State: clistyle.ProgressRunning, Detail: "settling bundled agent skills"}
	default:
		return
	}
	p.step = update.Step
	p.view.Update(update)
	if event.Kind != "download" || now.Sub(p.lastDraw) >= 100*time.Millisecond {
		p.draw(now)
	}
	if p.animate && p.view.Running() && p.stop == nil {
		p.startTicker(now)
	}
}

func (p *upgradeProgress) draw(now time.Time) {
	if p.failed {
		return
	}
	if p.animate && p.view.Running() && !p.hidden {
		_, err := io.WriteString(p.writer, "\x1b[?25l")
		if err != nil {
			p.failed = true
			return
		}
		p.hidden = true
	}
	p.failed = p.view.Write(p.writer, p.terminal) != nil
	p.lastDraw = now
}

func (p *upgradeProgress) startTicker(start time.Time) {
	p.stop, p.stopped = make(chan struct{}), make(chan struct{})
	go func() {
		defer close(p.stopped)
		ticker := time.NewTicker(clistyle.SpinnerTick)
		defer ticker.Stop()
		for {
			select {
			case now := <-ticker.C:
				p.mu.Lock()
				frame := uint(now.Sub(start) / clistyle.SpinnerTick)
				if p.view.Running() && frame != p.lastFrame {
					p.lastFrame = frame
					p.view.SetFrame(frame)
					p.draw(now)
				}
				p.mu.Unlock()
			case <-p.stop:
				return
			}
		}
	}()
}

func (p *upgradeProgress) settle(failed, warning bool) {
	if p == nil {
		return
	}
	p.mu.Lock()
	if failed {
		p.view.Update(clistyle.StepProgress{Step: p.step, State: clistyle.ProgressFailed, Detail: "stopped; inspect the reported installation outcome"})
	} else if warning {
		p.view.Update(clistyle.StepProgress{Step: clistyle.StepActivate, State: clistyle.ProgressWarning, Detail: "installed; skills need attention"})
	} else {
		p.view.Update(clistyle.StepProgress{Step: clistyle.StepActivate, State: clistyle.ProgressDone, Detail: "release and bundled skills ready"})
	}
	p.draw(p.now())
	p.mu.Unlock()
	p.close()
}

func (p *upgradeProgress) close() {
	if p == nil {
		return
	}
	if p.stop != nil {
		select {
		case <-p.stop:
		default:
			close(p.stop)
		}
		<-p.stopped
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.hidden {
		_, _ = io.WriteString(p.writer, "\x1b[?25h")
		p.hidden = false
	}
}
