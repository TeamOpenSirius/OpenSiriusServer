package circle

import (
	"unicode"
)

/////////////////// Grapheme Length ///////////////////

// socialGraphemeClass represents the social grapheme class data structure.
type socialGraphemeClass uint8

const (
	socialGraphemeOther socialGraphemeClass = iota
	socialGraphemeCR
	socialGraphemeLF
	socialGraphemeControl
	socialGraphemeExtend
	socialGraphemeZWJ
	socialGraphemeRegionalIndicator
	socialGraphemePrepend
	socialGraphemeSpacingMark
	socialGraphemeL
	socialGraphemeV
	socialGraphemeT
	socialGraphemeLV
	socialGraphemeLVT
)

// socialGraphemeLength computes grapheme length.
func socialGraphemeLength(value string) int {
	runes := []rune(value)
	if len(runes) == 0 {
		return 0
	}
	count := 1
	previousClass := socialGraphemeClassOf(runes[0])
	pictographicSequence := socialIsExtendedPictographic(runes[0])
	afterZWJ := false
	regionalIndicatorCount := 0
	if previousClass == socialGraphemeRegionalIndicator {
		regionalIndicatorCount = 1
	}
	for _, current := range runes[1:] {
		currentClass := socialGraphemeClassOf(current)
		currentWasPictographic := socialIsExtendedPictographic(current)
		join := false
		switch {
		case previousClass == socialGraphemeCR && currentClass == socialGraphemeLF:
			join = true
		case previousClass == socialGraphemeControl ||
			previousClass == socialGraphemeCR ||
			previousClass == socialGraphemeLF ||
			currentClass == socialGraphemeControl ||
			currentClass == socialGraphemeCR ||
			currentClass == socialGraphemeLF:
			join = false
		case previousClass == socialGraphemeL &&
			(currentClass == socialGraphemeL || currentClass == socialGraphemeV ||
				currentClass == socialGraphemeLV || currentClass == socialGraphemeLVT):
			join = true
		case (previousClass == socialGraphemeLV || previousClass == socialGraphemeV) &&
			(currentClass == socialGraphemeV || currentClass == socialGraphemeT):
			join = true
		case (previousClass == socialGraphemeLVT || previousClass == socialGraphemeT) &&
			currentClass == socialGraphemeT:
			join = true
		case currentClass == socialGraphemeExtend || currentClass == socialGraphemeZWJ:
			join = true
		case currentClass == socialGraphemeSpacingMark:
			join = true
		case previousClass == socialGraphemePrepend:
			join = true
		case afterZWJ && currentWasPictographic:
			join = true
		case previousClass == socialGraphemeRegionalIndicator &&
			currentClass == socialGraphemeRegionalIndicator &&
			regionalIndicatorCount%2 == 1:
			join = true
		}
		if !join {
			count++
		}
		if currentClass == socialGraphemeRegionalIndicator {
			if previousClass == socialGraphemeRegionalIndicator && join {
				regionalIndicatorCount++
			} else {
				regionalIndicatorCount = 1
			}
		} else {
			regionalIndicatorCount = 0
		}
		switch {
		case currentWasPictographic:
			pictographicSequence = true
			afterZWJ = false
		case currentClass == socialGraphemeExtend && pictographicSequence:
			if afterZWJ {
				pictographicSequence = false
			}
			afterZWJ = false
		case currentClass == socialGraphemeZWJ &&
			pictographicSequence && !afterZWJ:
			afterZWJ = true
		default:
			pictographicSequence = false
			afterZWJ = false
		}
		previousClass = currentClass
	}
	return count
}

// socialGraphemeClassOf computes grapheme class of.
func socialGraphemeClassOf(value rune) socialGraphemeClass {
	switch value {
	case '\r':
		return socialGraphemeCR
	case '\n':
		return socialGraphemeLF
	case 0x200d:
		return socialGraphemeZWJ
	}
	if value >= 0x1f1e6 && value <= 0x1f1ff {
		return socialGraphemeRegionalIndicator
	}
	if value >= 0xfe00 && value <= 0xfe0f ||
		value >= 0xe0020 && value <= 0xe007f ||
		value >= 0xe0100 && value <= 0xe01ef ||
		value >= 0x1f3fb && value <= 0x1f3ff ||
		unicode.Is(unicode.Mn, value) ||
		unicode.Is(unicode.Me, value) {
		return socialGraphemeExtend
	}
	if unicode.Is(unicode.Mc, value) {
		return socialGraphemeSpacingMark
	}
	if socialIsGraphemePrepend(value) {
		return socialGraphemePrepend
	}
	if unicode.Is(unicode.Cc, value) || unicode.Is(unicode.Zl, value) ||
		unicode.Is(unicode.Zp, value) {
		return socialGraphemeControl
	}
	switch {
	case value >= 0x1100 && value <= 0x115f ||
		value >= 0xa960 && value <= 0xa97c:
		return socialGraphemeL
	case value >= 0x1160 && value <= 0x11a7 ||
		value >= 0xd7b0 && value <= 0xd7c6:
		return socialGraphemeV
	case value >= 0x11a8 && value <= 0x11ff ||
		value >= 0xd7cb && value <= 0xd7fb:
		return socialGraphemeT
	case value >= 0xac00 && value <= 0xd7a3:
		if (value-0xac00)%28 == 0 {
			return socialGraphemeLV
		}
		return socialGraphemeLVT
	default:
		return socialGraphemeOther
	}
}

// socialIsGraphemePrepend computes is grapheme prepend.
func socialIsGraphemePrepend(value rune) bool {
	return value >= 0x0600 && value <= 0x0605 ||
		value == 0x06dd || value == 0x070f ||
		value >= 0x0890 && value <= 0x0891 ||
		value == 0x08e2 || value == 0x0d4e ||
		value == 0x110bd || value == 0x110cd ||
		value >= 0x111c2 && value <= 0x111c3 ||
		value == 0x1193f || value == 0x11941 ||
		value == 0x11a3a ||
		value >= 0x11a84 && value <= 0x11a89 ||
		value == 0x11d46 || value == 0x11f02
}

// socialIsExtendedPictographic computes is extended pictographic.
func socialIsExtendedPictographic(value rune) bool {
	return value == 0x00a9 || value == 0x00ae || value == 0x203c ||
		value == 0x2049 || value == 0x2122 || value == 0x2139 ||
		value >= 0x2194 && value <= 0x2199 ||
		value >= 0x21a9 && value <= 0x21aa ||
		value >= 0x2300 && value <= 0x23ff ||
		value >= 0x2600 && value <= 0x27bf ||
		value >= 0x2b00 && value <= 0x2bff ||
		value == 0x3030 || value == 0x303d ||
		value == 0x3297 || value == 0x3299 ||
		value >= 0x1f000 && value <= 0x1faff
}
