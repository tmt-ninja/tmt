package cli

import (
	"io"
	"math"
	"os"
	"slices"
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
	region   *clistyle.ProgressRegion
	products map[string]*upgradeProgressBlock
	// order is the plan's product order: a product's block takes its place
	// in it whatever order the products start in (native Screen::ranked).
	order []string
	// rows reads the terminal's rows before every frame; zero is unknown.
	rows      func() int
	now       func() time.Time
	animate   bool
	stop      chan struct{}
	stopped   chan struct{}
	hidden    bool
	failed    bool
	closed    bool
	block     upgradeProgressBlock
	lastDraw  time.Time
	lastFrame uint
}

type upgradeProgressBlock struct {
	view     *clistyle.Progress
	step     clistyle.Step
	transfer clistyle.Transfer
	started  time.Time
}

func newUpgradeProgress(writer io.Writer, json bool) *upgradeProgress {
	return newUpgradeProgressScreen(writer, json, false)
}

func newExtensionUpgradeProgress(writer io.Writer, json bool) *upgradeProgress {
	return newUpgradeProgressScreen(writer, json, true)
}

func newUpgradeProgressScreen(writer io.Writer, json, extensions bool) *upgradeProgress {
	if json {
		return nil
	}
	stream, _ := writer.(*os.File)
	interaction := clistyle.DetectInteraction(false, nil, stream, nil)
	live := interaction.Stdout && !interaction.Dumb
	terminal := outputTerminal(writer)
	p := &upgradeProgress{
		writer: writer, terminal: terminal, now: time.Now,
		animate: live && terminal.Depth != clistyle.NoColor,
	}
	if extensions {
		p.region = &clistyle.ProgressRegion{Live: live}
		p.products = make(map[string]*upgradeProgressBlock)
		p.rows = func() int {
			rows, _ := clistyle.ProbeRows(stream)
			return rows
		}
	} else {
		p.view = clistyle.NewProgress("Upgrading "+flavor.Binary, live)
	}
	return p
}

// planned records the plan's product order for the blocks of this screen
// (native_upgrade_command complete.rs :147-158, extensions.rs :124-130).
func (p *upgradeProgress) planned(products []string) *upgradeProgress {
	if p != nil {
		p.order = products
	}
	return p
}

func (p *upgradeProgress) observeExtension(record extensionProgressRecord) {
	p.observeExtensionWithVerb(record, "Upgrading")
}

func (p *upgradeProgress) observeExtensionWithVerb(record extensionProgressRecord, verb string) {
	event := record.Event
	if event.Kind == "settled" || event.Kind == "failed" {
		p.settleProduct(record.Product, verb, event.Kind == "failed", event.Warning != nil && *event.Warning)
		return
	}
	progress := release.NativeProgress{Kind: event.Kind, Version: event.Version}
	if event.ArchiveBytes != nil {
		progress.ArchiveBytes = *event.ArchiveBytes
	}
	if event.ReceivedBytes != nil {
		progress.ReceivedBytes = *event.ReceivedBytes
	}
	if event.TotalBytes != nil {
		progress.TotalBytes = *event.TotalBytes
	}
	p.observeProduct(record.Product, verb, progress)
}

func (p *upgradeProgress) observeProduct(product, verb string, event release.NativeProgress) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.closed {
		title := verb + " " + product
		p.observeBlock(p.productBlock(product, title), title, event)
	}
}

func (p *upgradeProgress) settleProduct(product, verb string, failed, warning bool) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.closed {
		p.productBlock(product, verb+" "+product).settle(failed, warning)
		p.draw(p.now())
		if p.hidden && !p.running() {
			p.restoreCursor()
		}
	}
}

// productBlock is called with the renderer mutex held.
func (p *upgradeProgress) productBlock(product, title string) *upgradeProgressBlock {
	block := p.products[product]
	if block == nil {
		rank := slices.Index(p.order, product)
		if rank < 0 {
			rank = math.MaxInt
		}
		block = &upgradeProgressBlock{view: p.region.AddRanked(title, rank), started: p.now()}
		p.products[product] = block
	}
	return block
}

func (p *upgradeProgress) observe(event release.NativeProgress) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.block.view = p.view
	p.observeBlock(&p.block, "Upgrading "+flavor.Binary, event)
}

func (p *upgradeProgress) observeBlock(block *upgradeProgressBlock, title string, event release.NativeProgress) {
	now := p.now()
	if !block.observe(title, event, now) {
		return
	}
	if event.Kind != "download" || now.Sub(p.lastDraw) >= extensionProgressInterval {
		p.draw(now)
	}
	if p.animate && p.running() && p.stop == nil {
		p.startTicker(now)
	}
}

func (b *upgradeProgressBlock) observe(title string, event release.NativeProgress, now time.Time) bool {
	var update clistyle.StepProgress
	switch event.Kind {
	case "selected":
		b.view.SetTitle(title + " " + event.Version)
		b.started = now
		b.transfer = clistyle.Transfer{TotalBytes: event.ArchiveBytes}
		update = clistyle.StepProgress{Step: clistyle.StepDownload, State: clistyle.ProgressRunning, Transfer: &b.transfer}
	case "download":
		b.transfer.ReceivedBytes = event.ReceivedBytes
		b.transfer.Elapsed = now.Sub(b.started)
		if event.TotalBytes != nil {
			b.transfer.TotalBytes = *event.TotalBytes
		}
		update = clistyle.StepProgress{Step: clistyle.StepDownload, State: clistyle.ProgressRunning, Transfer: &b.transfer}
	case "downloaded":
		update = clistyle.StepProgress{Step: clistyle.StepDownload, State: clistyle.ProgressDone, Transfer: &b.transfer}
	case "verifying":
		update = clistyle.StepProgress{Step: clistyle.StepVerify, State: clistyle.ProgressRunning, Detail: "checking release record and archive"}
	case "verified":
		update = clistyle.StepProgress{Step: clistyle.StepVerify, State: clistyle.ProgressDone, Detail: "checksum matches the release record; archive checked"}
	case "activating":
		update = clistyle.StepProgress{Step: clistyle.StepActivate, State: clistyle.ProgressRunning, Detail: "publishing verified release"}
	case "activated":
		update = clistyle.StepProgress{Step: clistyle.StepActivate, State: clistyle.ProgressRunning, Detail: "settling bundled agent skills"}
	default:
		return false
	}
	b.step = update.Step
	b.view.Update(update)
	return true
}

func (p *upgradeProgress) draw(now time.Time) {
	if p.failed {
		return
	}
	if p.animate && p.running() && !p.hidden {
		if err := clistyle.HideCursor(p.writer); err != nil {
			p.failed = true
			return
		}
		p.hidden = true
	}
	if p.region != nil {
		// Read each frame: the terminal may be resized while progress shows
		// (native_progress.rs View::paint :78-80).
		p.region.SetHeight(p.rows())
		p.failed = p.region.Write(p.writer, p.terminal) != nil
	} else {
		p.failed = p.view.Write(p.writer, p.terminal) != nil
	}
	p.lastDraw = now
}

func (p *upgradeProgress) running() bool {
	if p.region != nil {
		return p.region.Running()
	}
	return p.view.Running()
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
				if !p.closed && p.running() && frame != p.lastFrame {
					p.lastFrame = frame
					if p.region != nil {
						p.region.SetFrame(frame)
					} else {
						p.view.SetFrame(frame)
					}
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
	p.block.view = p.view
	p.block.settle(failed, warning)
	p.draw(p.now())
	p.mu.Unlock()
	p.close()
}

func (b *upgradeProgressBlock) settle(failed, warning bool) {
	if failed {
		b.view.Update(clistyle.StepProgress{Step: b.step, State: clistyle.ProgressFailed, Detail: "stopped; inspect the reported installation outcome"})
	} else if warning {
		b.view.Update(clistyle.StepProgress{Step: clistyle.StepActivate, State: clistyle.ProgressWarning, Detail: "installed; skills need attention"})
	} else {
		b.view.Update(clistyle.StepProgress{Step: clistyle.StepActivate, State: clistyle.ProgressDone, Detail: "release and bundled skills ready"})
	}
}

func (p *upgradeProgress) close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.closed = true
	if p.stop != nil {
		select {
		case <-p.stop:
		default:
			close(p.stop)
		}
	}
	p.restoreCursor()
	stopped := p.stopped
	p.mu.Unlock()
	if stopped != nil {
		<-stopped
	}
}

func (p *upgradeProgress) restoreCursor() {
	if p.hidden {
		_ = clistyle.ShowCursor(p.writer)
		p.hidden = false
	}
}
