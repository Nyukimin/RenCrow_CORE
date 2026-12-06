package routing

import "strings"

// StripQuotedAndCode keeps instruction text outside quoted and code spans.
func StripQuotedAndCode(message string) string {
	var builder strings.Builder
	var closing rune
	var closingBackticks int
	runes := []rune(message)
	for index := 0; index < len(runes); {
		current := runes[index]
		if current == '\n' && (closing == 0 || closing == '`') {
			builder.WriteRune(current)
		}
		if closing != 0 {
			if current == closing {
				if closing == '`' {
					count := 1
					for index+count < len(runes) && runes[index+count] == '`' {
						count++
					}
					if count >= closingBackticks {
						closing = 0
						closingBackticks = 0
						index += count
						continue
					}
				} else {
					closing = 0
				}
			}
			index++
			continue
		}
		if current == '>' && (index == 0 || runes[index-1] == '\n') {
			for index < len(runes) && runes[index] != '\n' {
				index++
			}
			continue
		}
		switch current {
		case '「':
			closing = '」'
		case '『':
			closing = '』'
		case '“':
			closing = '”'
		case '"':
			closing = '"'
		case '`':
			closing = '`'
			closingBackticks = 1
			for index+closingBackticks < len(runes) && runes[index+closingBackticks] == '`' {
				closingBackticks++
			}
		default:
			builder.WriteRune(current)
		}
		if closing != 0 {
			builder.WriteRune(' ')
		}
		index++
	}
	return builder.String()
}
