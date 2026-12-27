package tui

import (
	"bufio"
	"unicode/utf8"
)

type KeyType int

const (
	KeyRune KeyType = iota
	KeyUp
	KeyDown
	KeyLeft
	KeyRight
	KeyPageUp
	KeyPageDown
	KeyHome
	KeyEnd
	KeyEnter
	KeyEsc
	KeyBackspace
	KeyDelete
	KeyTab
	KeyF1
	KeyF2
	KeyF3
	KeyF4
	KeyF5
	KeyF6
	KeyF7
	KeyF8
	KeyF9
	KeyF10
)

type KeyEvent struct {
	Type KeyType
	Rune rune
}

type TermState struct {
	raw bool
}

// ParseKeyEvents decodes raw terminal byte sequences with zero latency
func ParseKeyEvents(b []byte) []KeyEvent {
	var events []KeyEvent
	i := 0
	for i < len(b) {
		if b[i] == 27 { // ESC sequence
			if i+1 >= len(b) {
				events = append(events, KeyEvent{Type: KeyEsc, Rune: 27})
				i++
				continue
			}
			if b[i+1] == '[' {
				if i+2 < len(b) {
					switch b[i+2] {
					case 'A':
						events = append(events, KeyEvent{Type: KeyUp})
						i += 3
						continue
					case 'B':
						events = append(events, KeyEvent{Type: KeyDown})
						i += 3
						continue
					case 'C':
						events = append(events, KeyEvent{Type: KeyRight})
						i += 3
						continue
					case 'D':
						events = append(events, KeyEvent{Type: KeyLeft})
						i += 3
						continue
					case 'H':
						events = append(events, KeyEvent{Type: KeyHome})
						i += 3
						continue
					case 'F':
						events = append(events, KeyEvent{Type: KeyEnd})
						i += 3
						continue
					case '1', '2', '3', '4', '5', '6':
						if i+3 < len(b) && b[i+3] == '~' {
							switch b[i+2] {
							case '1':
								events = append(events, KeyEvent{Type: KeyHome})
							case '2':
								events = append(events, KeyEvent{Type: KeyF2})
							case '3':
								events = append(events, KeyEvent{Type: KeyDelete})
							case '4':
								events = append(events, KeyEvent{Type: KeyEnd})
							case '5':
								events = append(events, KeyEvent{Type: KeyPageUp})
							case '6':
								events = append(events, KeyEvent{Type: KeyPageDown})
							}
							i += 4
							continue
						} else if (b[i+2] == '1' || b[i+2] == '2') && i+4 < len(b) && b[i+4] == '~' {
							if b[i+2] == '1' {
								switch b[i+3] {
								case '5':
									events = append(events, KeyEvent{Type: KeyF5})
								case '7':
									events = append(events, KeyEvent{Type: KeyF6})
								case '8':
									events = append(events, KeyEvent{Type: KeyF7})
								case '9':
									events = append(events, KeyEvent{Type: KeyF8})
								}
							} else if b[i+2] == '2' {
								switch b[i+3] {
								case '0':
									events = append(events, KeyEvent{Type: KeyF9})
								case '1':
									events = append(events, KeyEvent{Type: KeyF10})
								}
							}
							i += 5
							continue
						}
					}
				}
			} else if b[i+1] == 'O' {
				if i+2 < len(b) {
					switch b[i+2] {
					case 'A':
						events = append(events, KeyEvent{Type: KeyUp})
						i += 3
						continue
					case 'B':
						events = append(events, KeyEvent{Type: KeyDown})
						i += 3
						continue
					case 'C':
						events = append(events, KeyEvent{Type: KeyRight})
						i += 3
						continue
					case 'D':
						events = append(events, KeyEvent{Type: KeyLeft})
						i += 3
						continue
					case 'H':
						events = append(events, KeyEvent{Type: KeyHome})
						i += 3
						continue
					case 'F':
						events = append(events, KeyEvent{Type: KeyEnd})
						i += 3
						continue
					case 'P':
						events = append(events, KeyEvent{Type: KeyF1})
						i += 3
						continue
					case 'Q':
						events = append(events, KeyEvent{Type: KeyF2})
						i += 3
						continue
					case 'R':
						events = append(events, KeyEvent{Type: KeyF3})
						i += 3
						continue
					case 'S':
						events = append(events, KeyEvent{Type: KeyF4})
						i += 3
						continue
					}
				}
			}
			events = append(events, KeyEvent{Type: KeyEsc, Rune: 27})
			i++
			continue
		}

		if b[i] == '\r' || b[i] == '\n' {
			events = append(events, KeyEvent{Type: KeyEnter, Rune: '\n'})
			i++
			continue
		}
		if b[i] == 127 || b[i] == 8 {
			events = append(events, KeyEvent{Type: KeyBackspace, Rune: 127})
			i++
			continue
		}
		if b[i] == '\t' {
			events = append(events, KeyEvent{Type: KeyTab, Rune: '\t'})
			i++
			continue
		}

		// UTF-8 Rune decode
		r, size := utf8.DecodeRune(b[i:])
		if r != utf8.RuneError || size > 1 {
			events = append(events, KeyEvent{Type: KeyRune, Rune: r})
			i += size
		} else {
			events = append(events, KeyEvent{Type: KeyRune, Rune: rune(b[i])})
			i++
		}
	}
	return events
}

// ReadKeyEvent provides backwards-compatible single-event reading
func ReadKeyEvent(reader *bufio.Reader) (KeyEvent, error) {
	var buf [32]byte
	n, err := reader.Read(buf[:])
	if err != nil {
		return KeyEvent{Type: KeyRune, Rune: 0}, err
	}
	events := ParseKeyEvents(buf[:n])
	if len(events) > 0 {
		return events[0], nil
	}
	return KeyEvent{Type: KeyRune, Rune: 0}, nil
}
