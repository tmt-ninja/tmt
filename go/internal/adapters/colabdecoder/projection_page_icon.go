package colabdecoder

// validPageIcon matches the encrypted metadata grammar, which is narrower than
// Unicode grapheme segmentation. It accepts one emoji or the explicit sequences
// in the shared page-icon vectors.
func validPageIcon(value any) bool {
	text, ok := value.(string)
	if !ok || len(text) == 0 || len(text) > 32 {
		return false
	}
	points := []rune(text)
	if len(points) == 2 && regionalIndicator(points[0]) && regionalIndicator(points[1]) {
		return true
	}
	if first := points[0]; first >= '0' && first <= '9' || first == '#' || first == '*' {
		return len(points) == 2 && points[1] == 0x20e3 ||
			len(points) == 3 && points[1] == 0xfe0f && points[2] == 0x20e3
	}
	if len(points) >= 3 && points[0] == 0x1f3f4 && points[len(points)-1] == 0xe007f {
		for _, tag := range points[1 : len(points)-1] {
			if tag < 0xe0020 || tag > 0xe007e {
				return false
			}
		}
		return true
	}

	for len(points) != 0 {
		if !iconPictographic(points[0]) {
			return false
		}
		points = points[1:]
		if len(points) != 0 && points[0] == 0xfe0f {
			points = points[1:]
		}
		if len(points) != 0 && iconSkinTone(points[0]) {
			points = points[1:]
		}
		if len(points) == 0 {
			return true
		}
		if points[0] != 0x200d {
			return false
		}
		points = points[1:]
	}
	return false
}

func regionalIndicator(point rune) bool {
	return point >= 0x1f1e6 && point <= 0x1f1ff
}

func iconSkinTone(point rune) bool {
	return point >= 0x1f3fb && point <= 0x1f3ff
}

func iconPictographic(point rune) bool {
	if regionalIndicator(point) || iconSkinTone(point) {
		return false
	}
	switch point {
	case 0x3030, 0x303d, 0x3297, 0x3299, 0xa9, 0xae, 0x203c, 0x2049,
		0x2122, 0x2139, 0x24c2, 0x2934, 0x2935:
		return true
	}
	for _, span := range [][2]rune{
		{0x1f000, 0x1faff}, {0x2600, 0x27bf}, {0x2300, 0x23ff},
		{0x2b00, 0x2bff}, {0x2194, 0x21aa}, {0x25aa, 0x25fe},
	} {
		if point >= span[0] && point <= span[1] {
			return true
		}
	}
	return false
}
