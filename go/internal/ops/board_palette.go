package ops

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Palette editing is a disposable preview, just like the base picker.
// Presets only produce the existing board.theme tokens. No parallel
// configuration format, CLI theme write, or implicit save on exit.
var paletteRoles = [...]clistyle.Role{
	clistyle.RoleAccent, clistyle.RoleReview, clistyle.RoleWorking, clistyle.RoleWaiting,
	clistyle.RoleBlocked, clistyle.RoleLink, clistyle.RoleText, clistyle.RoleMuted,
	clistyle.RoleDim, clistyle.RoleTrack, clistyle.RoleSelection, clistyle.RoleConversation,
	clistyle.RoleKeycap, clistyle.RoleKeycapSelected,
}

type palettePaint [len(paletteRoles)]uint32
type studioPalette struct {
	name   string
	light  bool
	colors palettePaint
}

var studioPalettes = [...]studioPalette{
	// Slot zero is a private snapshot of the current colors. A customized
	// palette stays editable when the dialog is reopened or after a restart.
	{},
	// The tmt.ninja workshop: ink, paper and one vermilion.
	{"Workshop", false, palettePaint{
		0xff6a4d, 0xd3b8ea, 0x93d3a2, 0xf3bd5b, 0xff7d95, 0xa3cfda,
		0xfffef8, 0xc2c8c8, 0x8c9494, 0x262b2d, 0x4a2d27, 0x33393b, 0x42494b, 0x9a3322}},
	{"Lagoon", false, palettePaint{
		0x6ddbf6, 0xb9a1ff, 0x59dfb2, 0xffbf75, 0xff819a, 0x85baff,
		0xe5edf7, 0xa4b5cc, 0x74859f, 0x182537, 0x294966, 0x1e324a, 0x284058, 0x366586}},
	{"Iris", false, palettePaint{
		0xb7a0ff, 0xff9dd9, 0x71dbce, 0xffc67f, 0xff788c, 0x95cbff,
		0xf2eefe, 0xbab1d4, 0x9388ad, 0x28233c, 0x4a4069, 0x342c50, 0x403656, 0x654f92}},
	{"Cinder", false, palettePaint{
		0xffac78, 0xe8a0ce, 0xabdc93, 0xffd77e, 0xff7f8b, 0x9fd8ef,
		0xfff1e6, 0xcbb7aa, 0x9d8981, 0x302622, 0x593d32, 0x402d26, 0x503a32, 0x87513a}},
	{"Spruce", false, palettePaint{
		0x94e2be, 0xadbefc, 0xc2dd83, 0xf7c467, 0xff8886, 0x6dceec,
		0xe4f5ee, 0xa3c2b6, 0x77978d, 0x172c2a, 0x245348, 0x203c37, 0x2c4942, 0x396c5e}},
	{"Porcelain", true, palettePaint{
		0x085e9d, 0x7444a4, 0x00694c, 0x92531b, 0xad234a, 0x005f7d,
		0x152d46, 0x435a6b, 0x607688, 0xe8eff6, 0xbcd9ed, 0xd7e6f4, 0x40546c, 0x245881}},
	{"Paper", true, palettePaint{
		0xb02c17, 0x6d3f8f, 0x1f6238, 0x82490c, 0x9d1745, 0x1d5a6c,
		0x16191b, 0x454a4b, 0x5a6162, 0xf4f4ee, 0xf0c3b8, 0xdfe2dd, 0x393d3e, 0x8d2213}},
}

func (p studioPalette) settings() map[string]string {
	base := "tmt"
	if p.light {
		base = "tmt-light"
	}
	values := map[string]string{"base": base}
	for i, role := range paletteRoles {
		values[role.String()] = fmt.Sprintf("#%06x", p.colors[i])
	}
	return values
}
func (p studioPalette) theme() clistyle.Theme {
	t, err := clistyle.ParseTheme("board.theme", p.settings())
	if err != nil {
		panic(err)
	} // The only inputs are fixed roles and 24-bit values.
	return t
}

// Respect explicit custom tokens and low-color terminals.
func studioLook(l Look) Look {
	if l.Depth != clistyle.TrueColor || l.Theme != (clistyle.Theme{Base: l.Theme.Base}) {
		return l
	}
	light, known := terminalBackground()
	base := l.Theme.Resolve(known && light).Base
	switch base {
	case clistyle.ThemeDark:
		l.Theme = studioPalettes[1].theme()
	case clistyle.ThemeLight:
		l.Theme = studioPalettes[len(studioPalettes)-1].theme()
	}
	return l
}

type paletteEditor struct {
	opening                       Look
	initial                       studioPalette
	customizable                  bool
	drafts                        [len(studioPalettes)]studioPalette
	preset, tone                  int
	channel, drag                 int
	strips                        [3]tui.Rect
	tones, editing, waiting       bool
	hex, notice                   string
	save                          *Config
	outer, apply, persist, cancel tui.Rect
	names                         [len(studioPalettes)]tui.Rect
	swatches                      [len(paletteRoles)]tui.Rect
}

func (a *boardApp) openPalette() {
	if a.palette != nil || a.modalOpen() || a.input != nil || a.flow.open || a.tab != TabAgents {
		return
	}
	if a.look.Depth != clistyle.TrueColor {
		a.openThemePicker()
		return
	}
	p := &paletteEditor{opening: a.look, drafts: studioPalettes}
	p.initial = studioPalette{name: "Current", light: a.look.Theme.Base == clistyle.ThemeLight}
	p.customizable = true
	for i, role := range paletteRoles {
		ink := a.look.Theme.Ink(role, a.look.Depth)
		if ink.Kind != clistyle.InkRGB {
			p.customizable = false
		}
		p.initial.colors[i] = ink.RGB
	}
	p.drafts[0] = p.initial
	for i := 1; i < len(p.drafts); i++ {
		if p.drafts[i].theme() == a.look.Theme {
			p.preset = i
			break
		}
	}
	a.palette = p
}

func (p *paletteEditor) preview(a *boardApp) {
	a.look = p.opening
	if p.canApply() {
		a.look.Theme = p.drafts[p.preset].theme()
	}
}

func (p *paletteEditor) canApply() bool {
	return p.preset > 0 || p.customizable && p.drafts[0] != p.initial
}

func (p *paletteEditor) original(i int) studioPalette {
	if i == 0 {
		return p.initial
	}
	return studioPalettes[i]
}

func (p *paletteEditor) edit() {
	if p.preset == 0 && !p.customizable {
		p.notice = "Choose a palette before editing colors."
		return
	}
	p.editing, p.tones, p.hex = true, true, ""
	p.channel, p.drag = 0, -1
}

func (a *boardApp) palettePaste(text string) {
	p := a.palette
	if !p.editing {
		return
	}
	text = strings.TrimPrefix(strings.TrimSpace(text), "#")
	if len(text) == 6 {
		if _, err := strconv.ParseUint(text, 16, 24); err == nil {
			p.hex = strings.ToLower(text)
			p.notice = ""
			a.mixPreview()
			return
		}
	}
	p.notice = "Paste a six-digit color, e.g. #6ddbf6"
}

func (a *boardApp) paletteStep(n int) {
	p := a.palette
	if p.tones {
		p.tone = min(max(0, p.tone+n), len(paletteRoles)-1)
	} else {
		p.preset = min(max(0, p.preset+n), len(p.drafts)-1)
		p.preview(a)
	}
}

// Ask for a fresh baseline before confirmation. Config.write will reject a
// concurrent edit even if the user leaves the confirmation open for hours.
func (a *boardApp) paletteSave() {
	p := a.palette
	if !p.canApply() || p.waiting {
		return
	}
	p.waiting = true
	a.submit("", func(core *Core) func(*boardApp) {
		c, err := LoadConfig(core)
		return func(a *boardApp) {
			if a.palette != p {
				return
			}
			p.waiting = false
			if err != nil {
				p.notice = err.Message
				return
			}
			p.save = c
		}
	})
}

func (c *Config) savePalette(p studioPalette) *SquadError {
	values := p.settings()
	return c.write(func(d *editDocument) *SquadError {
		keys := []string{"base"}
		for _, r := range paletteRoles {
			keys = append(keys, r.String())
		}
		for _, k := range keys {
			if err := d.insertSetting([]string{"board", "theme", k}, tomlString(values[k])); err != nil {
				return invalidConfig(err.Error())
			}
		}
		draft, err := c.draftConfig(d)
		if err != nil {
			return err
		}
		if _, _, err = draft.Theme(""); err != nil {
			return err
		}
		_, _, err = draft.RefreshSetting("")
		return err
	})
}

func (a *boardApp) paletteKey(k tui.KeyEvent) {
	p := a.palette
	if k.Modifiers & ^tui.KeyModShift != 0 {
		return
	}
	p.notice = ""
	code := k.Code
	if p.waiting {
		if code.Kind == tui.KeyEsc && p.save == nil {
			a.look, a.palette = p.opening, nil
		}
		return
	}
	if p.save != nil {
		switch code {
		case tui.CharKey('y'):
			config, choice := p.save, p.drafts[p.preset]
			p.waiting = true
			a.submit("Saving board palette…", func(*Core) func(*boardApp) {
				err := config.savePalette(choice)
				return func(a *boardApp) {
					if a.palette != p {
						return
					}
					p.waiting, p.save = false, nil
					if err != nil {
						p.notice = err.Message
						return
					}
					a.palette = nil
					a.refreshWanted = true
					a.say("Board default saved · Squad overrides and CLI colors unchanged.")
				}
			})
		case tui.KeyCode{Kind: tui.KeyEsc}, tui.CharKey('n'):
			p.save = nil
		}
		return
	}
	if p.editing {
		a.mixKey(k)
		return
	}
	switch code {
	case tui.KeyCode{Kind: tui.KeyEsc}, tui.CharKey('p'):
		a.look, a.palette = p.opening, nil
	case tui.KeyCode{Kind: tui.KeyEnter}:
		a.palette = nil
		if p.canApply() {
			a.say("Palette applied to this session · p to edit")
		}
	case tui.KeyCode{Kind: tui.KeyDown}, tui.CharKey('j'):
		a.paletteStep(1)
	case tui.KeyCode{Kind: tui.KeyUp}, tui.CharKey('k'):
		a.paletteStep(-1)
	case tui.KeyCode{Kind: tui.KeyRight}:
		p.tones = true
	case tui.KeyCode{Kind: tui.KeyLeft}:
		p.tones = false
	case tui.KeyCode{Kind: tui.KeyTab}, tui.KeyCode{Kind: tui.KeyBackTab}:
		p.tones = !p.tones
	case tui.CharKey('e'):
		p.edit()
	case tui.CharKey('r'):
		d := &p.drafts[p.preset]
		original := p.original(p.preset)
		if p.tones {
			d.colors[p.tone] = original.colors[p.tone]
		} else {
			*d = original
		}
		p.preview(a)
	case tui.CharKey('S'):
		a.paletteSave()
	}
}

func (a *boardApp) paletteMouse(e tui.MouseEvent) {
	p := a.palette
	at := tui.Position{X: e.Column, Y: e.Row}
	if p.editing && a.mixMouse(e, at) {
		return
	}
	if p.editing || p.waiting || p.save != nil {
		for _, hit := range []tui.Rect{p.cancel, p.apply} {
			if !hit.Contains(at) {
				continue
			}
			if e.Kind == tui.MouseMoved {
				a.pointerCue = hit
			}
			if !left(e, tui.MouseDown) {
				return
			}
			switch {
			case hit == p.cancel:
				a.paletteKey(plainKey(tui.KeyCode{Kind: tui.KeyEsc}))
			case p.editing:
				a.paletteKey(plainKey(tui.KeyCode{Kind: tui.KeyEnter}))
			case p.save != nil:
				a.paletteKey(plainKey(tui.CharKey('y')))
			}
			return
		}
		return
	}
	if e.Kind == tui.MouseScrollUp || e.Kind == tui.MouseScrollDown {
		if !p.outer.Contains(at) {
			return
		}
		// The wheel follows the column under the pointer.
		for _, r := range p.names {
			if r.Contains(at) {
				p.tones = false
				break
			}
		}
		for _, r := range p.swatches {
			if r.Contains(at) {
				p.tones = true
				break
			}
		}
		if e.Kind == tui.MouseScrollUp {
			a.paletteStep(-1)
		} else {
			a.paletteStep(1)
		}
		return
	}
	tap := func(r tui.Rect) bool {
		if !r.Contains(at) {
			return false
		}
		if e.Kind == tui.MouseMoved {
			a.pointerCue = r
		}
		return left(e, tui.MouseDown)
	}
	for i, r := range p.names {
		if tap(r) {
			p.preset, p.tones = i, false
			p.preview(a)
			return
		}
	}
	for i, r := range p.swatches {
		if tap(r) {
			p.tone, p.tones = i, true
			p.edit()
			return
		}
	}
	switch {
	case tap(p.persist):
		a.paletteSave()
	case tap(p.apply):
		a.paletteKey(plainKey(tui.KeyCode{Kind: tui.KeyEnter}))
	case tap(p.cancel), left(e, tui.MouseDown) && !p.outer.Contains(at):
		a.paletteKey(plainKey(tui.KeyCode{Kind: tui.KeyEsc}))
	}
}

func (a *boardApp) paintPalette(b *tui.Buffer, body tui.Rect) {
	p := a.palette
	clear(p.names[:])
	clear(p.swatches[:])
	p.apply, p.cancel, p.persist = tui.Rect{}, tui.Rect{}, tui.Rect{}
	a.inputCaret = nil
	if p.editing {
		a.paintMixer(b)
		return
	}
	if body.Height < 20 {
		body = b.Area
	}
	w, h := min(body.Width, 74), min(body.Height, uint16(len(paletteRoles)+7))
	p.outer = tui.NewRect(body.X+(body.Width-w)/2, body.Y+(body.Height-h)/2, w, h)
	b.Clear(p.outer)
	l := a.look
	bright := l.role(clistyle.RoleAccent).WithModifier(tui.ModifierBold)
	muted := l.role(clistyle.RoleMuted)
	text := l.role(clistyle.RoleText)
	if w < 29 || h < 9 {
		tui.PaintLeft(b, p.outer, tui.StyledLine("Palette · Esc back", text))
		return
	}
	outline := tui.Outline{Border: bright, Title: tui.StyledLine(" Palette studio ", bright)}
	outline.PaintRounded(p.outer, b)
	block := outline.Inner(p.outer).Inner(1, 0)
	left := block.Width / 2
	if w < 56 {
		left = block.Width
		if p.tones {
			left = 0
		}
	}
	first := block.Y + 1
	count := int(block.Height) - 5
	line := func(y uint16) tui.Rect { return tui.NewRect(block.X, y, block.Width, 1) }
	if left > 0 {
		tui.PaintLeft(b, line(block.Y), tui.StyledLine(" PALETTES", muted))
		offset := max(0, p.preset-count+1)
		for i := offset; i < min(len(p.names), offset+count); i++ {
			r := tui.NewRect(block.X, first+uint16(i-offset), left-1, 1)
			p.names[i] = r
			d := p.drafts[i]
			name, theme := d.name, p.opening.Theme
			if i > 0 || d != p.initial {
				theme = d.theme()
			}
			if d != p.original(i) {
				name += " *"
			}
			s, mark := text, "  "
			if p.preset == i {
				mark = "› "
				s = bright
				if !p.tones {
					s = l.focusStyle()
				}
			}
			tui.PaintLeft(b, r, tui.StyledLine(fit(mark+name, int(r.Width)), s))
			if r.Width >= 21 {
				for j, role := range paletteRoles[:5] {
					style := tui.ScreenStyle(theme, role, l.Depth)
					tui.PaintLeft(b, tui.NewRect(r.Right()-11+2*uint16(j), r.Y, 2, 1), tui.StyledLine("██", style))
				}
			}
		}
		if count >= 13 {
			tui.PaintLeft(b, tui.NewRect(block.X, first+8, left-1, 1), tui.StyledLine(" Sample", muted))
			for i, t := range []string{"● Working", "◆ Waiting", "✕ Blocked", "◇ Review"} {
				role := []clistyle.Role{clistyle.RoleWorking, clistyle.RoleWaiting, clistyle.RoleBlocked, clistyle.RoleReview}[i]
				tui.PaintLeft(b, tui.NewRect(block.X, first+9+uint16(i), left-1, 1), tui.StyledLine(" "+t, l.role(role)))
			}
		}
	}
	if left < block.Width {
		tui.PaintLeft(b, tui.NewRect(block.X+left, block.Y, block.Width-left, 1), tui.StyledLine(" COLOR  ·  click or e to edit", muted))
		offset := max(0, p.tone-count+1)
		for i := offset; i < min(len(paletteRoles), offset+count); i++ {
			r := tui.NewRect(block.X+left, first+uint16(i-offset), block.Width-left, 1)
			p.swatches[i] = r
			role := paletteRoles[i]
			ink := l.Theme.Ink(role, l.Depth)
			s, mark := text, "  "
			if p.tones && p.tone == i {
				s = l.focusStyle()
				mark = "› "
			}
			value := "default"
			if ink.Kind == clistyle.InkRGB {
				value = fmt.Sprintf("#%06X", ink.RGB)
			}

			nameWidth := int(r.Width) - 14
			name := role.String()
			if nameWidth < clistyle.DisplayWidth(name)+2 && role == clistyle.RoleKeycapSelected {
				name = "hot key"
			}
			tui.PaintLeft(b, r, tui.StyledLine(fit(fit(mark+name, nameWidth), int(r.Width)), s))
			tui.PaintRight(b, r, tui.StyledLine(value+" ", s))
			if ink.Kind == clistyle.InkRGB {
				rgb := ink.RGB

				tui.PaintLeft(b, tui.NewRect(r.Right()-13, r.Y, 4, 1), tui.StyledLine("████", tui.NewStyle().WithFg(tui.RGBColor(uint8(rgb>>16), uint8(rgb>>8), uint8(rgb)))))
			}

		}
	}
	y := block.Bottom() - 3
	hint := "↑↓ preview   Tab tones   e hex   r reset"

	if p.waiting {
		hint = "Checking board settings…"
	}
	if p.waiting && p.save != nil {
		hint = "Saving the board default…"
	} else if p.save != nil {
		hint = "Replace default colors for all boards?"
		if block.Width < 39 {
			hint = "Save all board colors?"
		}
	}
	if p.waiting && p.save != nil {
		tui.PaintLeft(b, line(y), tui.StyledLine(hint, bright))
		return
	}
	if p.notice != "" {
		hint = singleLine(p.notice)
	}
	tui.PaintLeft(b, line(y), tui.StyledLine(hint, muted))
	var buttons []tui.ChipSpec
	apply, save, cancel := "⏎ Apply here", "S Save default…", "Esc Back"
	if block.Width < 43 {
		apply, save, cancel = "⏎ Use", "S Save", "Esc"
	}
	switch {
	case p.waiting:
	case p.save != nil:
		buttons = append(buttons, tui.ChipSpec{Label: "y Save", Style: roleChip("", clistyle.RoleWaiting, l).Style})
	case !p.waiting:
		buttons = append(buttons, tui.ChipSpec{Label: apply, Style: roleChip("", clistyle.RoleAccent, l).Style})
		if p.canApply() {
			buttons = append(buttons, tui.ChipSpec{Label: save, Style: l.keycap(false)})
		}
	}
	buttons = append(buttons, tui.ChipSpec{Label: cancel, Style: l.keycap(false)})
	hits := tui.PaintChips(b, line(y+2), buttons, clistyle.AlignLeft)
	if hit := hits[len(hits)-1]; hit != nil {
		p.cancel = *hit
	}
	if len(hits) > 1 && hits[0] != nil {
		p.apply = *hits[0]
	}
	if len(hits) == 3 && hits[1] != nil {
		p.persist = *hits[1]
	}
}

// RGB controls and hex input share the same pending value. Edits
// preview on the board without touching the palette until Enter.
func (p *paletteEditor) mixed() uint32 {
	if len(p.hex) == 6 {
		if value, err := strconv.ParseUint(p.hex, 16, 24); err == nil {
			return uint32(value)
		}
	}
	return p.drafts[p.preset].colors[p.tone]
}

func (a *boardApp) mixPreview() {
	p := a.palette
	draft := p.drafts[p.preset]
	draft.colors[p.tone] = p.mixed()
	a.look.Theme = draft.theme()
}

func (a *boardApp) setChannel(n int) {
	p := a.palette
	shift := uint(8 * (2 - p.channel))
	value := p.mixed()&^(0xff<<shift) | uint32(min(255, max(0, n)))<<shift
	p.hex = fmt.Sprintf("%06x", value)
	p.notice = ""
	a.mixPreview()
}

func (a *boardApp) mixKey(k tui.KeyEvent) {
	p := a.palette
	p.drag = -1
	switch k.Code.Kind {
	case tui.KeyEsc:
		p.editing = false
		p.preview(a)
	case tui.KeyUp, tui.KeyDown, tui.KeyTab, tui.KeyBackTab:
		step := 1
		if k.Code.Kind == tui.KeyUp || k.Code.Kind == tui.KeyBackTab || k.Code.Kind == tui.KeyTab && k.Modifiers.Contains(tui.KeyModShift) {
			step = -1
		}
		p.channel = (p.channel + step + 3) % 3
	case tui.KeyLeft, tui.KeyRight:
		step := 1
		if k.Modifiers.Contains(tui.KeyModShift) {
			step = 16
		}
		if k.Code.Kind == tui.KeyLeft {
			step = -step
		}
		a.setChannel(int(p.mixed()>>uint(8*(2-p.channel))&255) + step)
	case tui.KeyHome:
		a.setChannel(0)
	case tui.KeyEnd:
		a.setChannel(255)
	case tui.KeyBackspace:
		if len(p.hex) > 0 {
			p.hex = p.hex[:len(p.hex)-1]
			a.mixPreview()
		}
	case tui.KeyChar:
		if strings.ContainsRune("0123456789abcdefABCDEF", k.Code.Char) {
			if len(p.hex) == 6 {
				p.hex = ""
			}
			p.hex += strings.ToLower(string(k.Code.Char))
			a.mixPreview()
		}
	case tui.KeyEnter:
		if len(p.hex) != 6 && p.hex != "" {
			p.notice = "Enter all six hex digits."
			return
		}
		draft := p.drafts[p.preset]
		draft.colors[p.tone] = p.mixed()
		if issue := draft.contrastIssue(); issue != "" {
			p.notice = issue
			return
		}
		p.drafts[p.preset] = draft
		p.editing = false
		p.preview(a)
	}
}

func (a *boardApp) mixMouse(e tui.MouseEvent, at tui.Position) bool {
	p := a.palette
	if e.Kind == tui.MouseUp {
		p.drag = -1
		return true
	}
	if e.Kind == tui.MouseDown {
		p.drag = -1
	}
	for i, strip := range p.strips {
		if strip.Width < 2 {
			continue
		}
		if strip.Contains(at) {
			if left(e, tui.MouseDown) {
				p.drag, p.channel = i, i
			}
			if e.Kind == tui.MouseScrollUp || e.Kind == tui.MouseScrollDown {
				p.channel = i
				code := tui.KeyRight
				if e.Kind == tui.MouseScrollDown {
					code = tui.KeyLeft
				}
				a.mixKey(plainKey(tui.KeyCode{Kind: code}))
				return true
			}
		}
		if p.drag == i && (left(e, tui.MouseDown) || left(e, tui.MouseDrag)) {
			col := max(0, min(int(strip.Width)-1, int(at.X)-int(strip.X)))
			a.setChannel((col*255 + int(strip.Width)/2) / (int(strip.Width) - 1))
			return true
		}
	}
	if left(e, tui.MouseDown) && !p.outer.Contains(at) {
		a.mixKey(plainKey(tui.KeyCode{Kind: tui.KeyEsc}))
		return true
	}
	return false
}

// Screen brightness uses linear sRGB. The three main reading surfaces
// should remain distinguishable from the user's text and active controls.
func paletteLuma(color uint32) float64 {
	channel := func(n uint32) float64 {
		v := float64(n&255) / 255
		if v <= 0.04045 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}
	return 0.2126*channel(color>>16) + 0.7152*channel(color>>8) + 0.0722*channel(color)
}
func (d studioPalette) contrastIssue() string {
	t := d.theme()
	level := func(role clistyle.Role) float64 { return paletteLuma(t.Ink(role, clistyle.TrueColor).RGB) + 0.05 }
	for _, pair := range []struct {
		text, bg clistyle.Role
		min      float64
	}{
		{clistyle.RoleText, clistyle.RoleTrack, 3},
		{clistyle.RoleText, clistyle.RoleSelection, 3},
		{clistyle.RoleText, clistyle.RoleConversation, 3},
		{clistyle.RoleMuted, clistyle.RoleTrack, 2},
		{clistyle.RoleAccent, clistyle.RoleTrack, 2},
	} {
		l, r := level(pair.text), level(pair.bg)
		if max(l, r)/min(l, r) < pair.min {
			return "Low contrast · " + pair.text.String() + " / " + pair.bg.String()
		}
	}
	return ""
}

func (a *boardApp) paintMixer(b *tui.Buffer) {
	p := a.palette
	clear(p.strips[:])
	clear(p.names[:])
	clear(p.swatches[:])
	w, h := min(b.Area.Width, 66), min(b.Area.Height, 16)
	box := tui.NewRect(b.Area.X+(b.Area.Width-w)/2, b.Area.Y+(b.Area.Height-h)/2, w, h)
	p.outer = box
	b.Clear(box)
	// Keep the editor itself readable while testing extreme contrasts.
	l := Look{Theme: studioPalettes[1].theme(), Depth: clistyle.TrueColor}
	if p.drafts[p.preset].light {
		l.Theme = studioPalettes[len(studioPalettes)-1].theme()
	}
	ink := l.role(clistyle.RoleText)
	accent := l.role(clistyle.RoleAccent).WithModifier(tui.ModifierBold)
	if w < 25 || h < 10 {
		tui.PaintLeft(b, box, tui.StyledLine("Resize · Esc back", ink))
		return
	}
	// PaintLeft resets the background of its own spans. Fill only empty
	// backgrounds after paint, keeping the sliders and buttons intact.
	defer func() {
		surface := l.role(clistyle.RoleTrack).Bg
		for y := box.Y; y < box.Bottom(); y++ {
			for x := box.X; x < box.Right(); x++ {
				if c := b.At(x, y); c.Bg == tui.ResetColor {
					c.Bg = surface
				}
			}
		}
	}()
	outline := tui.Outline{Border: accent, Title: tui.StyledLine(" "+p.drafts[p.preset].name+" / "+paletteRoles[p.tone].String()+" ", accent)}
	outline.PaintRounded(box, b)
	inner := outline.Inner(box).Inner(1, 0)
	row := func(y uint16) tui.Rect { return tui.NewRect(inner.X, inner.Y+y, inner.Width, 1) }
	swatch := func(rgb uint32) tui.Span {
		return tui.StyledSpan("████", tui.NewStyle().WithFg(tui.RGBColor(uint8(rgb>>16), uint8(rgb>>8), uint8(rgb))))
	}
	value := p.mixed()
	hex := strings.ToUpper(p.hex) + strings.Repeat("_", 6-len(p.hex))
	shown := tui.LineFromSpans(swatch(p.drafts[p.preset].colors[p.tone]), tui.StyledSpan(" → ", l.role(clistyle.RoleMuted)), swatch(value), tui.StyledSpan("  #"+hex, ink.WithModifier(tui.ModifierBold)))
	tui.PaintLeft(b, row(0), shown)
	if len(p.hex) < 6 {
		a.inputCaret = ptr(tui.Position{X: inner.X + 14 + uint16(len(p.hex)), Y: inner.Y})
	}
	if inner.Width >= 37 {
		tui.PaintRight(b, row(0), tui.StyledLine(fmt.Sprintf("Now #%06X ", value), ink))
	}
	start, stride := uint16(1), uint16(1)
	if inner.Height >= 12 {
		start, stride = 3, 2
	}
	for i, label := range []string{"R", "G", "B"} {
		shift := uint(8 * (2 - i))
		channel := uint16(value >> shift & 255)
		area := row(start + stride*uint16(i))
		fg, mark := ink, "  "
		if p.channel == i {
			fg, mark = accent, "› "
		}
		tui.PaintLeft(b, area, tui.StyledLine(mark+label, fg))
		tui.PaintRight(b, area, tui.StyledLine(fmt.Sprintf("%3d ", channel), fg))
		bar := tui.NewRect(inner.X+4, area.Y, area.Width-9, 1)
		p.strips[i] = bar
		target := uint16((uint32(channel)*uint32(bar.Width-1) + 127) / 255)
		for j := range bar.Width {
			v := value&^(255<<shift) | (uint32(j)*255/uint32(bar.Width-1))<<shift
			c := tui.RGBColor(uint8(v>>16), uint8(v>>8), uint8(v))
			fill := tui.NewStyle().WithBg(c)
			s := " "
			if j == target {
				s = "│"
				if p.channel == i {
					s = "◆"
				}
				color := tui.RGBColor(255, 255, 255)
				if paletteLuma(v) > 0.18 {
					color = tui.RGBColor(0, 0, 0)
				}
				fill = fill.WithFg(color)
			}
			b.SetString(bar.X+j, area.Y, s, fill)
		}
	}
	y := inner.Height - 4
	if inner.Height >= 11 {
		tui.PaintLeft(b, row(y), tui.StyledLine("↑↓ channel   ←→ ±1   Shift ±16   drag to mix", ink))
	}
	msg, style := "Paste hex or type six digits", l.role(clistyle.RoleMuted)
	if p.notice != "" {
		msg, style = p.notice, l.role(clistyle.RoleWaiting)
	}
	tui.PaintLeft(b, row(y+1), tui.StyledLine(msg, style))
	hits := tui.PaintChips(b, row(inner.Height-1), []tui.ChipSpec{{Label: "⏎ Set", Style: roleChip("", clistyle.RoleAccent, l).Style}, {Label: "Esc Undo", Style: l.keycap(false)}}, clistyle.AlignLeft)
	if hits[0] != nil {
		p.apply = *hits[0]
	}
	if hits[1] != nil {
		p.cancel = *hits[1]
	}
}
