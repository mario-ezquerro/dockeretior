package vtscreen

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/mattn/go-runewidth"
)

// SGR tracks active terminal graphic rendition attributes and colors.
type SGR struct {
	Bold      bool
	Dim       bool
	Italic    bool
	Underline bool
	Reverse   bool
	FG        string
	BG        string
}

// Sequence returns the minimal ANSI SGR sequence, or "" when all attributes are default.
func (s SGR) Sequence() string {
	var parts []string
	if s.Bold {
		parts = append(parts, "1")
	}
	if s.Dim {
		parts = append(parts, "2")
	}
	if s.Italic {
		parts = append(parts, "3")
	}
	if s.Underline {
		parts = append(parts, "4")
	}
	if s.Reverse {
		parts = append(parts, "7")
	}
	if s.FG != "" {
		parts = append(parts, s.FG)
	}
	if s.BG != "" {
		parts = append(parts, s.BG)
	}
	if len(parts) == 0 {
		return ""
	}
	return "\x1b[0;" + strings.Join(parts, ";") + "m"
}

// ApplyParams updates s according to ANSI CSI ... m parameters.
func (s *SGR) ApplyParams(params []int) {
	if len(params) == 0 {
		*s = SGR{}
		return
	}
	for i := 0; i < len(params); i++ {
		p := params[i]
		switch {
		case p == 0:
			*s = SGR{}
		case p == 1:
			s.Bold = true
		case p == 2:
			s.Dim = true
		case p == 3:
			s.Italic = true
		case p == 4:
			s.Underline = true
		case p == 7:
			s.Reverse = true
		case p == 22:
			s.Bold = false
			s.Dim = false
		case p == 23:
			s.Italic = false
		case p == 24:
			s.Underline = false
		case p == 27:
			s.Reverse = false
		case (p >= 30 && p <= 37) || (p >= 90 && p <= 97):
			s.FG = strconv.Itoa(p)
		case p == 39:
			s.FG = ""
		case (p >= 40 && p <= 47) || (p >= 100 && p <= 107):
			s.BG = strconv.Itoa(p)
		case p == 49:
			s.BG = ""
		case p == 38 || p == 48:
			isFG := p == 38
			if i+2 < len(params) && params[i+1] == 5 {
				code := fmt.Sprintf("%d;5;%d", p, params[i+2])
				if isFG {
					s.FG = code
				} else {
					s.BG = code
				}
				i += 2
			} else if i+4 < len(params) && params[i+1] == 2 {
				code := fmt.Sprintf("%d;2;%d;%d;%d", p, params[i+2], params[i+3], params[i+4])
				if isFG {
					s.FG = code
				} else {
					s.BG = code
				}
				i += 4
			}
		}
	}
}

type cell struct {
	r     rune
	cont  bool
	style string
}

func blankCell(style string) cell {
	return cell{r: ' ', style: style}
}

type parseState int

const (
	stateNormal parseState = iota
	stateEsc
	stateCSI
	stateOSC
	stateOSCEsc
	stateCharset
)

// Snapshot is an immutable copy of the visible terminal grid.
type Snapshot struct {
	Width  int
	Height int
	cells  [][]cell
}

// RenderRange renders columns [startCol, endCol) of row with exact display width endCol-startCol.
// Wide-character boundary splits are replaced with styled spaces, and non-default styles end with \x1b[0m.
func (sn *Snapshot) RenderRange(row, startCol, endCol int) string {
	if sn == nil {
		return ""
	}
	if startCol < 0 {
		startCol = 0
	}
	if endCol > sn.Width {
		endCol = sn.Width
	}
	if startCol >= endCol {
		return ""
	}
	if row < 0 || row >= sn.Height || row >= len(sn.cells) {
		return strings.Repeat(" ", endCol-startCol)
	}

	line := sn.cells[row]
	var sb strings.Builder
	activeStyle := ""
	emittedNonDefault := false

	writeCell := func(r rune, st string) {
		if st != activeStyle {
			if st == "" {
				sb.WriteString("\x1b[0m")
			} else {
				sb.WriteString(st)
				emittedNonDefault = true
			}
			activeStyle = st
		}
		sb.WriteRune(r)
	}

	for col := startCol; col < endCol; {
		if col >= len(line) {
			writeCell(' ', "")
			col++
			continue
		}
		c := line[col]
		if c.cont {
			// Started inside the trailing half of a wide rune.
			writeCell(' ', c.style)
			col++
			continue
		}
		r := c.r
		if r == 0 {
			r = ' '
		}
		rw := runewidth.RuneWidth(r)
		if rw <= 0 {
			rw = 1
		}
		if rw == 2 {
			if col+1 >= endCol {
				// Wide rune would cross endCol; replace with a single space.
				writeCell(' ', c.style)
				col++
				continue
			}
			writeCell(r, c.style)
			col += 2
			continue
		}
		writeCell(r, c.style)
		col++
	}

	if activeStyle != "" || emittedNonDefault {
		if activeStyle != "" {
			sb.WriteString("\x1b[0m")
		}
	}
	return sb.String()
}

// RenderLine renders the full row [0, Width).
func (sn *Snapshot) RenderLine(row int) string {
	if sn == nil {
		return ""
	}
	return sn.RenderRange(row, 0, sn.Width)
}

// Screen maintains a lightweight VT100/ANSI screen mirror for transparent overlays over a PTY.
type Screen struct {
	mu           sync.Mutex
	width        int
	height       int
	cells        [][]cell
	curX         int
	curY         int
	pendingWrap  bool
	scrollTop    int
	scrollBottom int
	curSGR       SGR
	curStyle     string

	savedX     int
	savedY     int
	savedWrap  bool
	savedSGR   SGR
	savedStyle string

	inAlt    bool
	altCells [][]cell
	altX     int
	altY     int
	altWrap  bool
	altSGR   SGR
	altStyle string

	state   parseState
	csiBuf  []byte
	utf8Buf [utf8.UTFMax]byte
	utf8Len int
}

// New creates a Screen with the given dimensions (minimum 1x1).
func New(width, height int) *Screen {
	if width < 1 {
		width = 1
	}
	if height < 1 {
		height = 1
	}
	s := &Screen{
		width:        width,
		height:       height,
		cells:        makeGrid(width, height),
		scrollTop:    0,
		scrollBottom: height - 1,
	}
	return s
}

func makeGrid(w, h int) [][]cell {
	grid := make([][]cell, h)
	for y := 0; y < h; y++ {
		row := make([]cell, w)
		for x := 0; x < w; x++ {
			row[x] = blankCell("")
		}
		grid[y] = row
	}
	return grid
}

// Resize resizes the grid, preserving top-left visible cells and clamping cursor and scroll margins.
func (s *Screen) Resize(width, height int) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if width < 1 {
		width = 1
	}
	if height < 1 {
		height = 1
	}
	if width == s.width && height == s.height {
		return
	}

	next := makeGrid(width, height)
	copyH := min(s.height, height)
	copyW := min(s.width, width)
	for y := 0; y < copyH; y++ {
		copy(next[y][:copyW], s.cells[y][:copyW])
		// Avoid leaving a dangling half-wide rune on the new right border.
		if copyW > 0 && next[y][copyW-1].r != 0 && runewidth.RuneWidth(next[y][copyW-1].r) == 2 {
			if copyW >= width {
				next[y][copyW-1] = blankCell(next[y][copyW-1].style)
			}
		}
	}
	s.cells = next
	s.width = width
	s.height = height
	s.scrollTop = 0
	s.scrollBottom = height - 1
	if s.curX >= width {
		s.curX = width - 1
	}
	if s.curY >= height {
		s.curY = height - 1
	}
	s.pendingWrap = false
}

// Snapshot returns a deep copy of the current visible screen.
func (s *Screen) Snapshot() *Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()

	cp := make([][]cell, s.height)
	for y := 0; y < s.height; y++ {
		row := make([]cell, s.width)
		copy(row, s.cells[y])
		cp[y] = row
	}
	return &Snapshot{
		Width:  s.width,
		Height: s.height,
		cells:  cp,
	}
}

// Write feeds raw PTY output bytes into the VT100/ANSI screen state machine.
func (s *Screen) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, b := range p {
		s.feedByte(b)
	}
	return len(p), nil
}

func (s *Screen) feedByte(b byte) {
	switch s.state {
	case stateEsc:
		s.utf8Len = 0
		switch b {
		case '[':
			s.state = stateCSI
			s.csiBuf = s.csiBuf[:0]
		case ']':
			s.state = stateOSC
		case '(', ')', '*', '+':
			s.state = stateCharset
		case '7':
			s.saveCursor()
			s.state = stateNormal
		case '8':
			s.restoreCursor()
			s.state = stateNormal
		case 'M':
			s.reverseIndex()
			s.state = stateNormal
		case 'D':
			s.lineFeed()
			s.state = stateNormal
		case 'E':
			s.curX = 0
			s.pendingWrap = false
			s.lineFeed()
			s.state = stateNormal
		case 'c':
			s.fullReset()
			s.state = stateNormal
		default:
			s.state = stateNormal
		}
		return

	case stateCharset:
		s.state = stateNormal
		return

	case stateOSC:
		if b == 0x07 {
			s.state = stateNormal
		} else if b == 0x1b {
			s.state = stateOSCEsc
		}
		return

	case stateOSCEsc:
		if b == '\\' {
			s.state = stateNormal
		} else if b == 0x1b {
			s.state = stateOSCEsc
		} else {
			s.state = stateOSC
		}
		return

	case stateCSI:
		if b >= 0x40 && b <= 0x7e {
			s.handleCSI(string(s.csiBuf), b)
			s.csiBuf = s.csiBuf[:0]
			s.state = stateNormal
			return
		}
		if b == 0x1b {
			s.csiBuf = s.csiBuf[:0]
			s.state = stateEsc
			return
		}
		if len(s.csiBuf) < 128 {
			s.csiBuf = append(s.csiBuf, b)
		}
		return
	}

	// stateNormal
	if b == 0x1b {
		s.utf8Len = 0
		s.state = stateEsc
		return
	}
	if b < 0x20 || b == 0x7f {
		s.utf8Len = 0
		switch b {
		case '\r':
			s.curX = 0
			s.pendingWrap = false
		case '\n', '\v', '\f':
			s.lineFeed()
		case '\b':
			if s.pendingWrap {
				s.pendingWrap = false
			} else if s.curX > 0 {
				s.curX--
			}
		case '\t':
			s.pendingWrap = false
			next := ((s.curX / 8) + 1) * 8
			if next >= s.width {
				next = s.width - 1
			}
			s.curX = next
		}
		return
	}

	if b < 0x80 && s.utf8Len == 0 {
		s.putRune(rune(b))
		return
	}

	// Streaming UTF-8 decoder safe across arbitrary chunk splits.
	if s.utf8Len == 0 {
		if b >= 0x80 && b < 0xc0 {
			return // stray continuation byte
		}
	} else if b < 0x80 || b >= 0xc0 {
		// Invalid sequence; flush buffer and re-feed current byte.
		s.utf8Len = 0
		s.feedByte(b)
		return
	}
	if s.utf8Len < len(s.utf8Buf) {
		s.utf8Buf[s.utf8Len] = b
		s.utf8Len++
	}
	if utf8.FullRune(s.utf8Buf[:s.utf8Len]) {
		r, _ := utf8.DecodeRune(s.utf8Buf[:s.utf8Len])
		s.utf8Len = 0
		if r != utf8.RuneError {
			s.putRune(r)
		}
	} else if s.utf8Len >= utf8.UTFMax {
		s.utf8Len = 0
	}
}

func (s *Screen) putRune(r rune) {
	rw := runewidth.RuneWidth(r)
	if rw == 0 {
		return
	}
	if s.pendingWrap {
		s.curX = 0
		s.pendingWrap = false
		s.lineFeed()
	}
	if rw == 2 && s.curX >= s.width-1 {
		if s.width > 1 {
			s.clearCell(s.curX, s.curY, s.curStyle)
			s.curX = 0
			s.lineFeed()
		} else {
			rw = 1
		}
	}

	// Clear any broken wide rune overwritten at curX.
	s.clearCell(s.curX, s.curY, s.curStyle)
	s.cells[s.curY][s.curX] = cell{r: r, style: s.curStyle}
	if rw == 2 && s.curX+1 < s.width {
		s.clearCell(s.curX+1, s.curY, s.curStyle)
		s.cells[s.curY][s.curX+1] = cell{cont: true, style: s.curStyle}
		s.curX += 2
	} else {
		s.curX++
	}

	if s.curX >= s.width {
		s.curX = s.width - 1
		s.pendingWrap = true
	}
}

func (s *Screen) clearCell(x, y int, style string) {
	if y < 0 || y >= s.height || x < 0 || x >= s.width {
		return
	}
	c := s.cells[y][x]
	if c.cont && x > 0 {
		s.cells[y][x-1] = blankCell(s.cells[y][x-1].style)
	} else if c.r != 0 && runewidth.RuneWidth(c.r) == 2 && x+1 < s.width && s.cells[y][x+1].cont {
		s.cells[y][x+1] = blankCell(s.cells[y][x+1].style)
	}
	s.cells[y][x] = blankCell(style)
}

func (s *Screen) lineFeed() {
	s.pendingWrap = false
	if s.curY == s.scrollBottom {
		s.scrollUp(1)
		return
	}
	if s.curY < s.height-1 {
		s.curY++
	}
}

func (s *Screen) reverseIndex() {
	s.pendingWrap = false
	if s.curY == s.scrollTop {
		s.scrollDown(1)
		return
	}
	if s.curY > 0 {
		s.curY--
	}
}

func (s *Screen) scrollUp(n int) {
	if n <= 0 {
		return
	}
	regionH := s.scrollBottom - s.scrollTop + 1
	if n > regionH {
		n = regionH
	}
	for i := 0; i < n; i++ {
		for y := s.scrollTop; y < s.scrollBottom; y++ {
			s.cells[y] = s.cells[y+1]
		}
		row := make([]cell, s.width)
		for x := 0; x < s.width; x++ {
			row[x] = blankCell(s.curStyle)
		}
		s.cells[s.scrollBottom] = row
	}
}

func (s *Screen) scrollDown(n int) {
	if n <= 0 {
		return
	}
	regionH := s.scrollBottom - s.scrollTop + 1
	if n > regionH {
		n = regionH
	}
	for i := 0; i < n; i++ {
		for y := s.scrollBottom; y > s.scrollTop; y-- {
			s.cells[y] = s.cells[y-1]
		}
		row := make([]cell, s.width)
		for x := 0; x < s.width; x++ {
			row[x] = blankCell(s.curStyle)
		}
		s.cells[s.scrollTop] = row
	}
}

func (s *Screen) saveCursor() {
	s.savedX = s.curX
	s.savedY = s.curY
	s.savedWrap = s.pendingWrap
	s.savedSGR = s.curSGR
	s.savedStyle = s.curStyle
}

func (s *Screen) restoreCursor() {
	s.curX = min(s.width-1, max(0, s.savedX))
	s.curY = min(s.height-1, max(0, s.savedY))
	s.pendingWrap = s.savedWrap
	s.curSGR = s.savedSGR
	s.curStyle = s.savedStyle
}

func (s *Screen) enterAltScreen() {
	if s.inAlt {
		return
	}
	s.inAlt = true
	s.altCells = s.cells
	s.altX = s.curX
	s.altY = s.curY
	s.altWrap = s.pendingWrap
	s.altSGR = s.curSGR
	s.altStyle = s.curStyle

	s.cells = makeGrid(s.width, s.height)
	s.curX = 0
	s.curY = 0
	s.pendingWrap = false
	s.scrollTop = 0
	s.scrollBottom = s.height - 1
}

func (s *Screen) leaveAltScreen() {
	if !s.inAlt {
		return
	}
	s.inAlt = false
	if len(s.altCells) == s.height && (s.height == 0 || len(s.altCells[0]) == s.width) {
		s.cells = s.altCells
	} else {
		// Resize saved primary screen if terminal changed size while in alt mode.
		next := makeGrid(s.width, s.height)
		copyH := min(len(s.altCells), s.height)
		for y := 0; y < copyH; y++ {
			copyW := min(len(s.altCells[y]), s.width)
			copy(next[y][:copyW], s.altCells[y][:copyW])
		}
		s.cells = next
	}
	s.altCells = nil
	s.curX = min(s.width-1, max(0, s.altX))
	s.curY = min(s.height-1, max(0, s.altY))
	s.pendingWrap = s.altWrap
	s.curSGR = s.altSGR
	s.curStyle = s.altStyle
	s.scrollTop = 0
	s.scrollBottom = s.height - 1
}

func (s *Screen) fullReset() {
	s.inAlt = false
	s.altCells = nil
	s.cells = makeGrid(s.width, s.height)
	s.curX = 0
	s.curY = 0
	s.pendingWrap = false
	s.scrollTop = 0
	s.scrollBottom = s.height - 1
	s.curSGR = SGR{}
	s.curStyle = ""
}

func parseCSIParams(raw string) ([]int, bool) {
	priv := false
	if strings.HasPrefix(raw, "?") {
		priv = true
		raw = raw[1:]
	}
	if raw == "" {
		return nil, priv
	}
	parts := strings.Split(raw, ";")
	params := make([]int, len(parts))
	for i, pt := range parts {
		if pt == "" {
			params[i] = 0
			continue
		}
		val, err := strconv.Atoi(pt)
		if err != nil {
			params[i] = 0
			continue
		}
		params[i] = val
	}
	return params, priv
}

func paramAt(params []int, idx, fallback int) int {
	if idx >= len(params) || params[idx] == 0 {
		return fallback
	}
	return params[idx]
}

func (s *Screen) handleCSI(raw string, final byte) {
	params, priv := parseCSIParams(raw)

	if priv {
		if final == 'h' || final == 'l' {
			for _, p := range params {
				if p == 1049 || p == 1047 || p == 47 {
					if final == 'h' {
						s.enterAltScreen()
					} else {
						s.leaveAltScreen()
					}
				}
			}
		}
		return
	}

	switch final {
	case 'H', 'f':
		row := paramAt(params, 0, 1) - 1
		col := paramAt(params, 1, 1) - 1
		s.curY = min(s.height-1, max(0, row))
		s.curX = min(s.width-1, max(0, col))
		s.pendingWrap = false
	case 'A':
		n := paramAt(params, 0, 1)
		s.curY = max(0, s.curY-n)
		s.pendingWrap = false
	case 'B':
		n := paramAt(params, 0, 1)
		s.curY = min(s.height-1, s.curY+n)
		s.pendingWrap = false
	case 'C':
		n := paramAt(params, 0, 1)
		s.curX = min(s.width-1, s.curX+n)
		s.pendingWrap = false
	case 'D':
		n := paramAt(params, 0, 1)
		s.curX = max(0, s.curX-n)
		s.pendingWrap = false
	case 'G':
		col := paramAt(params, 0, 1) - 1
		s.curX = min(s.width-1, max(0, col))
		s.pendingWrap = false
	case 'd':
		row := paramAt(params, 0, 1) - 1
		s.curY = min(s.height-1, max(0, row))
		s.pendingWrap = false
	case 'J':
		mode := 0
		if len(params) > 0 {
			mode = params[0]
		}
		s.eraseDisplay(mode)
	case 'K':
		mode := 0
		if len(params) > 0 {
			mode = params[0]
		}
		s.eraseLine(mode)
	case 'L':
		n := paramAt(params, 0, 1)
		if s.curY >= s.scrollTop && s.curY <= s.scrollBottom {
			oldTop := s.scrollTop
			s.scrollTop = s.curY
			s.scrollDown(n)
			s.scrollTop = oldTop
		}
	case 'M':
		n := paramAt(params, 0, 1)
		if s.curY >= s.scrollTop && s.curY <= s.scrollBottom {
			oldTop := s.scrollTop
			s.scrollTop = s.curY
			s.scrollUp(n)
			s.scrollTop = oldTop
		}
	case 'P':
		n := paramAt(params, 0, 1)
		row := s.cells[s.curY]
		if s.curX+n >= s.width {
			for x := s.curX; x < s.width; x++ {
				row[x] = blankCell(s.curStyle)
			}
		} else {
			copy(row[s.curX:], row[s.curX+n:])
			for x := s.width - n; x < s.width; x++ {
				row[x] = blankCell(s.curStyle)
			}
		}
		s.pendingWrap = false
	case '@':
		n := paramAt(params, 0, 1)
		row := s.cells[s.curY]
		if s.curX+n < s.width {
			copy(row[s.curX+n:], row[s.curX:s.width-n])
		}
		end := min(s.width, s.curX+n)
		for x := s.curX; x < end; x++ {
			row[x] = blankCell(s.curStyle)
		}
		s.pendingWrap = false
	case 'S':
		s.scrollUp(paramAt(params, 0, 1))
	case 'T':
		s.scrollDown(paramAt(params, 0, 1))
	case 'r':
		top := paramAt(params, 0, 1) - 1
		bot := paramAt(params, 1, s.height) - 1
		if top < 0 {
			top = 0
		}
		if bot >= s.height {
			bot = s.height - 1
		}
		if top < bot {
			s.scrollTop = top
			s.scrollBottom = bot
		}
		s.curX = 0
		s.curY = 0
		s.pendingWrap = false
	case 'm':
		s.curSGR.ApplyParams(params)
		s.curStyle = s.curSGR.Sequence()
	case 's':
		s.saveCursor()
	case 'u':
		s.restoreCursor()
	}
}

func (s *Screen) eraseDisplay(mode int) {
	switch mode {
	case 0:
		for x := s.curX; x < s.width; x++ {
			s.cells[s.curY][x] = blankCell(s.curStyle)
		}
		for y := s.curY + 1; y < s.height; y++ {
			for x := 0; x < s.width; x++ {
				s.cells[y][x] = blankCell(s.curStyle)
			}
		}
	case 1:
		for y := 0; y < s.curY; y++ {
			for x := 0; x < s.width; x++ {
				s.cells[y][x] = blankCell(s.curStyle)
			}
		}
		for x := 0; x <= s.curX && x < s.width; x++ {
			s.cells[s.curY][x] = blankCell(s.curStyle)
		}
	case 2, 3:
		for y := 0; y < s.height; y++ {
			for x := 0; x < s.width; x++ {
				s.cells[y][x] = blankCell(s.curStyle)
			}
		}
	}
}

func (s *Screen) eraseLine(mode int) {
	switch mode {
	case 0:
		for x := s.curX; x < s.width; x++ {
			s.cells[s.curY][x] = blankCell(s.curStyle)
		}
	case 1:
		for x := 0; x <= s.curX && x < s.width; x++ {
			s.cells[s.curY][x] = blankCell(s.curStyle)
		}
	case 2:
		for x := 0; x < s.width; x++ {
			s.cells[s.curY][x] = blankCell(s.curStyle)
		}
	}
}
