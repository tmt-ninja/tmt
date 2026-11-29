package vt100

func (s *Screen) csi(params []parameter, intermediate []byte, final byte) {
	var mode uint16
	if len(params) != 0 {
		mode = params[0].value
	}
	if len(intermediate) != 0 {
		if intermediate[0] == '?' {
			switch final {
			case 'h', 'l':
				s.privateModes(params, final == 'h')
			case 'J', 'K':
				s.erase(final, mode)
			}
		}
		return
	}
	if final == 'm' {
		s.rendition(params)
		return
	}
	one, two := 1, 1
	if len(params) > 0 {
		one = max(1, int(params[0].value))
		_, rest := takeParameter(params)
		if len(rest) > 0 {
			two = max(1, int(rest[0].value))
		}
	}
	g := s.grid()
	switch final {
	case 'A', 'F':
		g.moveRow(-one)
		if final == 'F' {
			g.pos.col = 0
		}
	case 'B', 'E':
		g.moveRow(one)
		if final == 'E' {
			g.pos.col = 0
		}
	case 'C':
		g.pos.col = min(g.cols-1, g.pos.col+one)
	case 'D':
		g.pos.col = max(0, g.pos.col-one)
	case 'G':
		g.pos.col = min(g.cols-1, one-1)
	case 'H':
		g.setPosition(one-1, two-1)
	case 'd':
		g.pos.row = min(len(g.rows)-1, one-1)
	case 'J', 'K':
		s.erase(final, mode)
	case 'L':
		g.insertLines(one)
	case 'M':
		g.deleteLines(one)
	case '@':
		g.insertCells(one)
	case 'P':
		g.deleteCells(one)
	case 'S', 'T':
		g.scroll(one, final == 'T')
	case 'X':
		g.rows[g.pos.row].erase(g.pos.col, min(g.cols, g.pos.col+one), s.attrs)
	case 'r':
		bottom := len(g.rows)
		_, rest := takeParameter(params)
		if len(rest) > 0 && rest[0].value != 0 {
			bottom = int(rest[0].value)
		}
		g.setScrollRegion(one-1, bottom-1)
	}
}

func takeParameter(params []parameter) (group, rest []parameter) {
	for i, param := range params {
		if !param.more {
			return params[:i+1], params[i+1:]
		}
	}
	return params, nil
}

func (s *Screen) privateModes(params []parameter, enabled bool) {
	for len(params) > 0 {
		var group []parameter
		group, params = takeParameter(params)
		if len(group) != 1 {
			continue
		}
		switch group[0].value {
		case 1:
			s.modes.ApplicationCursor = enabled
		case 6:
			s.grid().origin = enabled
			s.grid().setPosition(0, 0)
		case 25:
			s.modes.HideCursor = !enabled
		case 47:
			s.modes.AlternateScreen = enabled
		case 1049:
			if enabled {
				s.escape(nil, '7')
				rows, cols := s.Size()
				s.alternate = newGrid(int(rows), int(cols))
			}
			s.modes.AlternateScreen = enabled
			if !enabled {
				s.escape(nil, '8')
			}
		case 2004:
			s.modes.BracketedPaste = enabled
		case 9:
			setMode(&s.modes.Mouse, MousePress, enabled)
		case 1000:
			setMode(&s.modes.Mouse, MousePressRelease, enabled)
		case 1002:
			setMode(&s.modes.Mouse, MouseButtonMotion, enabled)
		case 1003:
			setMode(&s.modes.Mouse, MouseAnyMotion, enabled)
		case 1005:
			setMode(&s.modes.MouseEncoding, MouseUTF8, enabled)
		case 1006:
			setMode(&s.modes.MouseEncoding, MouseSGR, enabled)
		}
	}
}

func setMode[T ~uint8](current *T, value T, enable bool) {
	if enable {
		*current = value
	} else if *current == value {
		*current = 0
	}
}

func (s *Screen) rendition(params []parameter) {
	if len(params) == 0 {
		s.attrs = Attributes{}
		return
	}
	for len(params) > 0 {
		var group []parameter
		group, params = takeParameter(params)
		code := group[0].value
		if code == 38 || code == 48 {
			values := group[1:]
			if len(values) == 0 {
				var selector []parameter
				selector, params = takeParameter(params)
				if len(selector) != 1 {
					return
				}
				count := colorComponents(selector[0].value)
				// The mode and its components are separate parameters in
				// semicolon form. A subparameter there aborts the rendition.
				var sequence [4]parameter
				sequence[0] = selector[0]
				if count == 0 || len(params) < count {
					return
				}
				for i := range count {
					if params[i].more {
						return
					}
					sequence[i+1] = params[i]
				}
				values, params = sequence[:count+1], params[count:]
			}
			color, valid, malformed := extendedColor(values)
			if malformed {
				return
			}
			if valid {
				if code == 38 {
					s.attrs.Foreground = color
				} else {
					s.attrs.Background = color
				}
			}
		} else if len(group) == 1 {
			s.attrs.basic(code)
		}
	}
}

func colorComponents(mode uint16) int {
	switch mode {
	case 2:
		return 3
	case 5:
		return 1
	default:
		return 0
	}
}

func extendedColor(values []parameter) (color Color, valid, malformed bool) {
	mode := values[0].value
	count := colorComponents(mode)
	if count == 0 || count+1 != len(values) {
		return Color{}, false, false
	}
	for _, component := range values[1:] {
		if component.value > 255 {
			return Color{}, false, true
		}
	}
	if mode == 5 {
		return Color{Kind: ColorIndexed, Index: uint8(values[1].value)}, true, false
	}
	return Color{Kind: ColorRGB, Red: uint8(values[1].value), Green: uint8(values[2].value), Blue: uint8(values[3].value)}, true, false
}

func (a *Attributes) basic(code uint16) {
	switch {
	case code == 0:
		*a = Attributes{}
	case code == 1:
		a.Bold, a.Dim = true, false
	case code == 2:
		a.Bold, a.Dim = false, true
	case code == 3 || code == 23:
		a.Italic = code == 3
	case code == 4 || code == 24:
		a.Underline = code == 4
	case code == 7 || code == 27:
		a.Inverse = code == 7
	case code == 22:
		a.Bold, a.Dim = false, false
	case 30 <= code && code <= 37:
		a.Foreground = Color{Kind: ColorIndexed, Index: uint8(code - 30)}
	case code == 39:
		a.Foreground = Color{}
	case 40 <= code && code <= 47:
		a.Background = Color{Kind: ColorIndexed, Index: uint8(code - 40)}
	case code == 49:
		a.Background = Color{}
	case 90 <= code && code <= 97:
		a.Foreground = Color{Kind: ColorIndexed, Index: uint8(code - 82)}
	case 100 <= code && code <= 107:
		a.Background = Color{Kind: ColorIndexed, Index: uint8(code - 92)}
	}
}
