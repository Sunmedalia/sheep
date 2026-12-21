package tui

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"dodo/internal/clipboard"
	"dodo/internal/daemon"
	"dodo/internal/terminal"
	"github.com/gdamore/tcell/v3"
	"github.com/rivo/uniseg"
)

const maxPasteBytes = 1 << 20 // 1 MiB safety cap for bracketed paste buffering

type pasteState struct {
	active   bool
	buf      strings.Builder
	overflow bool
}

// renderSurface is the minimal drawing surface needed by App.Draw and pane
// renderers. Both a single tcell.Screen (standalone mode) and mirrorScreen
// (multi-terminal daemon mode) implement it.
type renderSurface interface {
	Size() (int, int)
	Fill(rune, tcell.Style)
	FillArea(x, y, w, h int, ch rune, style tcell.Style)
	Put(x, y int, str string, style tcell.Style) (string, int)
	Get(x, y int) (string, tcell.Style, int)
	HideCursor()
	ShowCursor(x, y int)
	SetCursorStyle(cs tcell.CursorStyle, color ...tcell.Color)
	Show()
	Sync()
}

var (
	_ renderSurface = (tcell.Screen)(nil)
	_ renderSurface = (*mirrorScreen)(nil)
)

type frameCell struct {
	str   string
	style tcell.Style
	width uint8 // 0 = wide-char continuation cell, 1 = normal, 2 = wide
}

type frameSnapshot struct {
	viewW       int
	viewH       int
	clientCount int
	policyLabel string

	fillRune    rune
	fillStyle   tcell.Style
	marginStyle tcell.Style
	borderStyle tcell.Style
	mutedStyle  tcell.Style
	ascii       bool

	cells []frameCell

	cursorVisible bool
	cursorX       int
	cursorY       int
	cursorStyle   tcell.CursorStyle
	cursorColors  []tcell.Color
}

type clientCtrlKind uint8

const (
	clientCtrlMouse clientCtrlKind = iota
	clientCtrlNotify
	clientCtrlBeep
	clientCtrlClipboard
	clientCtrlRawOSC
)

type clientCtrlOp struct {
	kind   clientCtrlKind
	enable bool
	title  string
	body   string
	data   []byte
}

const maxQueuedClientCtrlOps = 32

type attachedClient struct {
	projectSwitch bool
	switchRoot    string
	id            uint64
	screen        tcell.Screen
	remoteTTY     *daemon.RemoteTty
	colorTTY      *terminal.ColorTty
	clientEnv     map[string]string
	iconCaps      terminal.IconCapabilities
	multiplexer   clipboard.Multiplexer
	term          string
	colorFGBG     string
	noColor       bool
	isSSH         bool
	focused       bool
	ascii         bool
	width         int
	height        int
	lastMouseBtns tcell.ButtonMask
	prefix        string
	view          *clientView
	termLocked    bool
	lockedPending []*tcell.EventKey
	paste         pasteState
	stopPoll      chan struct{}
	pollDone      chan struct{}

	// Independent non-blocking async render loop (sole owner of screen once started).
	asyncRender    bool
	mailMu         sync.Mutex
	latestFrame    *frameSnapshot
	pendingSync    bool
	ctrlOps        []clientCtrlOp
	frameWakeCh    chan struct{}
	stopRender     chan struct{}
	renderDone     chan struct{}
	stopRenderOnce sync.Once
}

func (c *attachedClient) startRenderLoop() {
	if c == nil || c.screen == nil || c.asyncRender {
		return
	}
	w, h := c.screen.Size()
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	c.width, c.height = w, h
	c.asyncRender = true
	c.frameWakeCh = make(chan struct{}, 1)
	c.stopRender = make(chan struct{})
	c.renderDone = make(chan struct{})
	go c.renderLoop()
}

func (c *attachedClient) stopRenderLoop() {
	if c == nil || !c.asyncRender {
		return
	}
	c.stopRenderOnce.Do(func() {
		close(c.stopRender)
	})
	<-c.renderDone
}

// enqueueFrame replaces any unconsumed older frame with snap (drop-old-keep-latest)
// and wakes the client's renderLoop without blocking the caller.
func (c *attachedClient) enqueueFrame(snap *frameSnapshot, forceSync bool) {
	if c == nil || !c.asyncRender {
		return
	}
	c.mailMu.Lock()
	c.latestFrame = snap
	if forceSync {
		c.pendingSync = true
	}
	c.mailMu.Unlock()
	select {
	case c.frameWakeCh <- struct{}{}:
	default:
	}
}

// enqueueSync schedules a screen.Sync() on the client's renderLoop without
// touching c.screen from the UI goroutine.
func (c *attachedClient) enqueueSync() {
	if c == nil {
		return
	}
	if !c.asyncRender {
		if c.screen != nil {
			c.screen.Sync()
		}
		return
	}
	c.mailMu.Lock()
	c.pendingSync = true
	c.mailMu.Unlock()
	select {
	case c.frameWakeCh <- struct{}{}:
	default:
	}
}

func (c *attachedClient) enqueueCtrl(op clientCtrlOp) {
	if c == nil {
		return
	}
	if !c.asyncRender {
		c.applyCtrlOp(op)
		return
	}
	c.mailMu.Lock()
	if len(c.ctrlOps) >= maxQueuedClientCtrlOps {
		c.ctrlOps = c.ctrlOps[1:]
	}
	c.ctrlOps = append(c.ctrlOps, op)
	c.mailMu.Unlock()
	select {
	case c.frameWakeCh <- struct{}{}:
	default:
	}
}

func (c *attachedClient) applyCtrlOp(op clientCtrlOp) {
	switch op.kind {
	case clientCtrlMouse:
		if c.screen == nil {
			return
		}
		if op.enable && !strings.EqualFold(strings.TrimSpace(c.clientEnv["TCELL_MOUSE"]), "disable") {
			c.screen.EnableMouse(defaultMouseFlags)
		} else {
			c.screen.DisableMouse()
		}
	case clientCtrlNotify:
		if c.screen != nil {
			c.screen.ShowNotification(op.title, op.body)
		}
	case clientCtrlBeep:
		if c.screen != nil {
			_ = c.screen.Beep()
		}
	case clientCtrlClipboard:
		if len(op.data) == 0 {
			return
		}
		if c.multiplexer != clipboard.MultiplexerNone && c.colorTTY != nil {
			seq := clipboard.EncodeOSC52Passthrough(string(op.data), c.multiplexer)
			if seq != "" {
				_, _ = c.colorTTY.Write([]byte(seq))
				return
			}
		}
		if c.screen != nil {
			c.screen.SetClipboard(op.data)
		}
	case clientCtrlRawOSC:
		if c.colorTTY != nil && len(op.data) > 0 {
			_, _ = c.colorTTY.Write(op.data)
		}
	}
}

func (c *attachedClient) renderLoop() {
	defer close(c.renderDone)
	var previous *frameSnapshot
	for {
		select {
		case <-c.stopRender:
			return
		case <-c.frameWakeCh:
		}
		for {
			select {
			case <-c.stopRender:
				return
			default:
			}
			c.mailMu.Lock()
			ops := c.ctrlOps
			c.ctrlOps = nil
			snap := c.latestFrame
			c.latestFrame = nil
			needSync := c.pendingSync
			c.pendingSync = false
			c.mailMu.Unlock()

			for _, op := range ops {
				c.applyCtrlOp(op)
			}
			if snap != nil {
				previous = renderFrame(c.screen, snap, previous, needSync)
			} else if needSync && c.screen != nil {
				previous = nil
				c.screen.Sync()
			}

			c.mailMu.Lock()
			hasMore := c.latestFrame != nil || c.pendingSync || len(c.ctrlOps) > 0
			c.mailMu.Unlock()
			if !hasMore {
				break
			}
		}
	}
}

func renderSnapshotToScreen(scr tcell.Screen, snap *frameSnapshot, forceSync bool) {
	renderFrame(scr, snap, nil, forceSync)
}

// Compare against the last frame actually displayed by this client. The
// mailbox may skip arbitrarily many intermediate snapshots.
func renderFrame(scr tcell.Screen, snap, prev *frameSnapshot, forceSync bool) *frameSnapshot {
	if scr == nil || snap == nil || snap.viewW <= 0 || snap.viewH <= 0 {
		return nil
	}
	cw, ch := scr.Size()
	if cw < 1 {
		cw = 1
	}
	if ch < 1 {
		ch = 1
	}

	exact := cw == snap.viewW && ch == snap.viewH
	incremental := exact && !forceSync && prev != nil && prev.viewW == cw && prev.viewH == ch && prev.fillStyle == snap.fillStyle && prev.fillRune == snap.fillRune
	if cw > snap.viewW || ch > snap.viewH {
		scr.Fill(' ', snap.marginStyle)
		scr.FillArea(0, 0, min(cw, snap.viewW), min(ch, snap.viewH), snap.fillRune, snap.fillStyle)
		drawClientMarginOnScreen(scr, cw, ch, snap)
	} else if !incremental {
		scr.Fill(snap.fillRune, snap.fillStyle)
	}

	drawW := min(cw, snap.viewW)
	drawH := min(ch, snap.viewH)
	fillStr := string(snap.fillRune)

	for y := 0; y < drawH; y++ {
		rowOff := y * snap.viewW
		if incremental {
			end := rowOff + drawW
			if slices.Equal(prev.cells[rowOff:end], snap.cells[rowOff:end]) {
				continue
			}
			// Clear the complete changed row, including stale wide glyph tails.
			scr.FillArea(0, y, drawW, 1, snap.fillRune, snap.fillStyle)
		}
		for x := 0; x < drawW; x++ {
			cell := snap.cells[rowOff+x]
			if cell.width == 0 {
				continue
			}
			if cell.width == 2 && x+2 > drawW {
				continue
			}
			if cell.width == 1 && cell.str == fillStr && cell.style == snap.fillStyle {
				continue
			}
			scr.Put(x, y, cell.str, cell.style)
		}
	}

	// Non-destructive viewport overflow hint when a smaller terminal is watching
	// under windowSizePolicy="latest".
	if (cw < snap.viewW || ch < snap.viewH) && ch >= 1 {
		hint := fmt.Sprintf(" viewport %dx%d < active %dx%d (press key to resize) ", cw, ch, snap.viewW, snap.viewH)
		scr.FillArea(0, ch-1, cw, 1, ' ', snap.mutedStyle)
		putRawOnScreen(scr, 0, ch-1, cw, fitLabel(hint, cw), snap.mutedStyle)
	}

	if snap.cursorVisible && snap.cursorX >= 0 && snap.cursorY >= 0 && snap.cursorX < drawW && snap.cursorY < drawH {
		scr.SetCursorStyle(snap.cursorStyle, snap.cursorColors...)
		scr.ShowCursor(snap.cursorX, snap.cursorY)
	} else {
		scr.HideCursor()
	}

	if forceSync {
		scr.Sync()
	} else {
		scr.Show()
	}
	if exact {
		return snap
	}
	return nil
}

func drawClientMarginOnScreen(scr tcell.Screen, cw, ch int, snap *frameSnapshot) {
	vGlyph, hGlyph, cornerGlyph := "│", "─", "╯"
	if snap.ascii {
		vGlyph, hGlyph, cornerGlyph = "|", "-", "+"
	}
	policy := snap.policyLabel
	if policy == "" {
		policy = "smallest"
	}
	if cw > snap.viewW {
		for y := 0; y < min(ch, snap.viewH); y++ {
			scr.Put(snap.viewW, y, vGlyph, snap.borderStyle)
		}
	}
	if ch > snap.viewH {
		for x := 0; x < min(cw, snap.viewW); x++ {
			scr.Put(x, snap.viewH, hGlyph, snap.borderStyle)
		}
		if cw > snap.viewW {
			scr.Put(snap.viewW, snap.viewH, cornerGlyph, snap.borderStyle)
		}
		caption := fmt.Sprintf(" %d clients · %dx%d (%s) ", snap.clientCount, snap.viewW, snap.viewH, policy)
		if snap.ascii {
			caption = fmt.Sprintf(" %d clients | %dx%d (%s) ", snap.clientCount, snap.viewW, snap.viewH, policy)
		}
		maxW := min(cw, snap.viewW) - 4
		if maxW >= 12 {
			putRawOnScreen(scr, 2, snap.viewH, maxW, fitLabel(caption, maxW), snap.mutedStyle)
		}
		return
	}
	if rightW := cw - snap.viewW - 2; rightW >= 10 && snap.viewH >= 2 {
		putRawOnScreen(scr, snap.viewW+2, 0, rightW, fitLabel(fmt.Sprintf("%d clients", snap.clientCount), rightW), snap.mutedStyle)
		putRawOnScreen(scr, snap.viewW+2, 1, rightW, fitLabel(fmt.Sprintf("%dx%d", snap.viewW, snap.viewH), rightW), snap.mutedStyle)
	}
}

type clientEvent struct {
	clientID uint64
	ev       tcell.Event
	closed   bool
}

// mirrorScreen broadcasts a single shared viewport to all attached remote
// screens. Real attached clients run independent non-blocking renderLoop
// goroutines fed by a 1-slot latest-frame mailbox (drop-old-keep-latest), so a
// stalled client can never block healthy clients or the UI event loop.
type mirrorScreen struct {
	clients      []*attachedClient
	viewW        int
	viewH        int
	policy       string // "smallest" (default) | "latest"
	lastActiveID uint64

	marginStyle tcell.Style
	borderStyle tcell.Style
	mutedStyle  tcell.Style
	ascii       bool

	// Master in-memory frame buffer written once per App.Draw().
	fillRune      rune
	fillStyle     tcell.Style
	cells         []frameCell
	cursorVisible bool
	cursorX       int
	cursorY       int
	cursorStyle   tcell.CursorStyle
	cursorColors  []tcell.Color
}

func newMirrorScreen() *mirrorScreen {
	return &mirrorScreen{
		policy:   "smallest",
		fillRune: ' ',
	}
}

func (m *mirrorScreen) setPolicy(policy string) bool {
	if policy != "latest" {
		policy = "smallest"
	}
	if m.policy == policy {
		return false
	}
	m.policy = policy
	return m.recomputeSize()
}

func (m *mirrorScreen) setLastActive(id uint64) bool {
	if id == 0 || m.lastActiveID == id {
		return false
	}
	m.lastActiveID = id
	if m.policy == "latest" {
		return m.recomputeSize()
	}
	return false
}

func (m *mirrorScreen) setTheme(marginSt, borderSt, mutedSt tcell.Style, ascii bool) {
	m.marginStyle = marginSt
	m.borderStyle = borderSt
	m.mutedStyle = mutedSt
	m.ascii = ascii
}

func (m *mirrorScreen) count() int {
	return len(m.clients)
}

func (m *mirrorScreen) activePrefix() string {
	for _, c := range m.clients {
		if c.prefix != "" {
			return c.prefix
		}
	}
	return ""
}

func (m *mirrorScreen) activeTermLocked() bool {
	for _, c := range m.clients {
		if c.termLocked {
			return true
		}
	}
	return false
}

func (m *mirrorScreen) anyFocused() bool {
	for _, c := range m.clients {
		if c.focused {
			return true
		}
	}
	return false
}

func (m *mirrorScreen) find(id uint64) *attachedClient {
	for _, c := range m.clients {
		if c.id == id {
			return c
		}
	}
	return nil
}

func (m *mirrorScreen) add(c *attachedClient) (sizeChanged bool) {
	if c != nil && !c.asyncRender && c.screen != nil {
		w, h := c.screen.Size()
		c.width, c.height = max(1, w), max(1, h)
	}
	m.clients = append(m.clients, c)
	if c != nil {
		m.lastActiveID = c.id
	}
	return m.recomputeSize()
}

func (m *mirrorScreen) remove(id uint64) (*attachedClient, bool) {
	for i, c := range m.clients {
		if c.id == id {
			m.clients = append(m.clients[:i], m.clients[i+1:]...)
			if m.lastActiveID == id {
				if len(m.clients) > 0 {
					m.lastActiveID = m.clients[len(m.clients)-1].id
				} else {
					m.lastActiveID = 0
				}
			}
			return c, m.recomputeSize()
		}
	}
	return nil, false
}

func (m *mirrorScreen) takeAll() []*attachedClient {
	all := m.clients
	m.clients = nil
	m.viewW, m.viewH = 0, 0
	m.lastActiveID = 0
	m.cells = nil
	return all
}

func (m *mirrorScreen) ensureBuffer() {
	want := m.viewW * m.viewH
	if want <= 0 {
		m.cells = nil
		return
	}
	if len(m.cells) != want {
		m.cells = make([]frameCell, want)
	}
}

func (m *mirrorScreen) recomputeSize() bool {
	if len(m.clients) == 0 {
		changed := m.viewW != 0 || m.viewH != 0
		m.viewW, m.viewH = 0, 0
		m.cells = nil
		return changed
	}
	for _, c := range m.clients {
		if !c.asyncRender && c.screen != nil {
			w, h := c.screen.Size()
			c.width, c.height = max(1, w), max(1, h)
		} else {
			if c.width < 1 {
				c.width = 1
			}
			if c.height < 1 {
				c.height = 1
			}
		}
	}

	var targetW, targetH int
	if m.policy == "latest" {
		active := m.find(m.lastActiveID)
		if active == nil {
			active = m.clients[len(m.clients)-1]
			m.lastActiveID = active.id
		}
		targetW, targetH = active.width, active.height
	} else {
		for i, c := range m.clients {
			if i == 0 || c.width < targetW {
				targetW = c.width
			}
			if i == 0 || c.height < targetH {
				targetH = c.height
			}
		}
	}

	changed := targetW != m.viewW || targetH != m.viewH
	m.viewW, m.viewH = targetW, targetH
	m.ensureBuffer()
	return changed
}

func (m *mirrorScreen) Size() (int, int) {
	return m.viewW, m.viewH
}

func (m *mirrorScreen) Fill(ch rune, style tcell.Style) {
	m.fillRune = ch
	m.fillStyle = style
	m.ensureBuffer()
	fillCell := frameCell{str: string(ch), style: style, width: 1}
	for i := range m.cells {
		m.cells[i] = fillCell
	}
	// Synchronous fallback for lightweight unit tests that don't run renderLoop.
	n := len(m.clients)
	for _, c := range m.clients {
		if c.asyncRender {
			continue
		}
		if c.width <= m.viewW && c.height <= m.viewH {
			c.screen.Fill(ch, style)
			continue
		}
		c.screen.Fill(' ', m.marginStyle)
		c.screen.FillArea(0, 0, min(c.width, m.viewW), min(c.height, m.viewH), ch, style)
		drawClientMarginOnScreen(c.screen, c.width, c.height, &frameSnapshot{
			viewW:       m.viewW,
			viewH:       m.viewH,
			clientCount: n,
			policyLabel: m.policy,
			marginStyle: m.marginStyle,
			borderStyle: m.borderStyle,
			mutedStyle:  m.mutedStyle,
			ascii:       m.ascii,
		})
	}
}

func putRawOnScreen(scr tcell.Screen, x, y, maxW int, s string, st tcell.Style) {
	if scr == nil || maxW <= 0 || s == "" {
		return
	}
	g := uniseg.NewGraphemes(s)
	pos := 0
	for g.Next() {
		w := max(1, g.Width())
		if pos+w > maxW {
			break
		}
		scr.Put(x+pos, y, g.Str(), st)
		pos += w
	}
}

func (m *mirrorScreen) FillArea(x, y, w, h int, ch rune, style tcell.Style) {
	if x < 0 {
		w += x
		x = 0
	}
	if y < 0 {
		h += y
		y = 0
	}
	if x+w > m.viewW {
		w = m.viewW - x
	}
	if y+h > m.viewH {
		h = m.viewH - y
	}
	if w <= 0 || h <= 0 {
		return
	}
	m.ensureBuffer()
	cell := frameCell{str: string(ch), style: style, width: 1}
	for row := y; row < y+h; row++ {
		off := row * m.viewW
		for col := x; col < x+w; col++ {
			m.cells[off+col] = cell
		}
	}
	for _, c := range m.clients {
		if c.asyncRender {
			continue
		}
		clW := min(w, c.width-x)
		clH := min(h, c.height-y)
		if clW > 0 && clH > 0 {
			c.screen.FillArea(x, y, clW, clH, ch, style)
		}
	}
}

func (m *mirrorScreen) Put(x, y int, str string, style tcell.Style) (string, int) {
	if x < 0 || y < 0 || x >= m.viewW || y >= m.viewH {
		return "", 0
	}
	gw := 1
	rem := ""
	cellStr := str
	if len(str) == 0 {
		cellStr = " "
	} else if !fastSingleWidthGlyph(str) {
		g := uniseg.NewGraphemes(str)
		if g.Next() {
			cellStr = g.Str()
			gw = max(1, g.Width())
			if x+gw > m.viewW {
				return "", 0
			}
			rem = str[len(cellStr):]
		}
	}
	m.ensureBuffer()
	idx := y*m.viewW + x
	// Clear paired cell if overwriting part of a previous wide grapheme.
	if m.cells[idx].width == 0 && x > 0 {
		m.cells[idx-1] = frameCell{str: " ", style: m.fillStyle, width: 1}
	} else if m.cells[idx].width == 2 && x+1 < m.viewW {
		m.cells[idx+1] = frameCell{str: " ", style: m.fillStyle, width: 1}
	}
	m.cells[idx] = frameCell{str: cellStr, style: style, width: uint8(min(2, gw))}
	if gw == 2 && x+1 < m.viewW {
		if m.cells[idx+1].width == 2 && x+2 < m.viewW {
			m.cells[idx+2] = frameCell{str: " ", style: m.fillStyle, width: 1}
		}
		m.cells[idx+1] = frameCell{width: 0}
	}

	for _, c := range m.clients {
		if c.asyncRender {
			continue
		}
		if x+gw <= c.width && y < c.height {
			rem, gw = c.screen.Put(x, y, str, style)
		}
	}
	return rem, gw
}

func (m *mirrorScreen) Get(x, y int) (string, tcell.Style, int) {
	if x < 0 || y < 0 || x >= m.viewW || y >= m.viewH {
		return " ", tcell.StyleDefault, 1
	}
	idx := y*m.viewW + x
	if idx >= 0 && idx < len(m.cells) {
		c := m.cells[idx]
		return c.str, c.style, int(c.width)
	}
	if len(m.clients) == 0 || m.clients[0].asyncRender {
		return " ", tcell.StyleDefault, 1
	}
	return m.clients[0].screen.Get(x, y)
}

func (m *mirrorScreen) HideCursor() {
	m.cursorVisible = false
	for _, c := range m.clients {
		if !c.asyncRender {
			c.screen.HideCursor()
		}
	}
}

func (m *mirrorScreen) ShowCursor(x, y int) {
	if x < 0 || y < 0 || x >= m.viewW || y >= m.viewH {
		m.HideCursor()
		return
	}
	m.cursorVisible = true
	m.cursorX = x
	m.cursorY = y
	for _, c := range m.clients {
		if !c.asyncRender {
			if x < c.width && y < c.height {
				c.screen.ShowCursor(x, y)
			} else {
				c.screen.HideCursor()
			}
		}
	}
}

func (m *mirrorScreen) SetCursorStyle(cs tcell.CursorStyle, color ...tcell.Color) {
	m.cursorStyle = cs
	m.cursorColors = append(m.cursorColors[:0], color...)
	for _, c := range m.clients {
		if !c.asyncRender {
			c.screen.SetCursorStyle(cs, color...)
		}
	}
}

func (m *mirrorScreen) buildSnapshot() *frameSnapshot {
	if m.viewW <= 0 || m.viewH <= 0 || len(m.cells) != m.viewW*m.viewH {
		return nil
	}
	cellsCopy := make([]frameCell, len(m.cells))
	copy(cellsCopy, m.cells)
	var colorsCopy []tcell.Color
	if len(m.cursorColors) > 0 {
		colorsCopy = append([]tcell.Color(nil), m.cursorColors...)
	}
	return &frameSnapshot{
		viewW:         m.viewW,
		viewH:         m.viewH,
		clientCount:   len(m.clients),
		policyLabel:   m.policy,
		fillRune:      m.fillRune,
		fillStyle:     m.fillStyle,
		marginStyle:   m.marginStyle,
		borderStyle:   m.borderStyle,
		mutedStyle:    m.mutedStyle,
		ascii:         m.ascii,
		cells:         cellsCopy,
		cursorVisible: m.cursorVisible,
		cursorX:       m.cursorX,
		cursorY:       m.cursorY,
		cursorStyle:   m.cursorStyle,
		cursorColors:  colorsCopy,
	}
}

func (m *mirrorScreen) present(forceSync bool) {
	if len(m.clients) == 0 {
		return
	}
	var snap *frameSnapshot
	for _, c := range m.clients {
		if c.asyncRender {
			if snap == nil {
				snap = m.buildSnapshot()
			}
			c.enqueueFrame(snap, forceSync)
			continue
		}
		if forceSync {
			c.screen.Sync()
		} else {
			c.screen.Show()
		}
	}
}

func (m *mirrorScreen) Show() {
	m.present(false)
}

func (m *mirrorScreen) Sync() {
	m.present(true)
}

func (m *mirrorScreen) setMouseCapture(enabled bool) {
	op := clientCtrlOp{kind: clientCtrlMouse, enable: enabled}
	for _, c := range m.clients {
		c.enqueueCtrl(op)
	}
}

func (m *mirrorScreen) showNotification(title, body string) {
	op := clientCtrlOp{kind: clientCtrlNotify, title: title, body: body}
	for _, c := range m.clients {
		c.enqueueCtrl(op)
	}
}

func (m *mirrorScreen) beep() {
	op := clientCtrlOp{kind: clientCtrlBeep}
	for _, c := range m.clients {
		c.enqueueCtrl(op)
	}
}

func (m *mirrorScreen) setClipboard(data []byte) {
	if len(data) == 0 {
		return
	}
	cp := append([]byte(nil), data...)
	op := clientCtrlOp{kind: clientCtrlClipboard, data: cp}
	for _, c := range m.clients {
		c.enqueueCtrl(op)
	}
}

func (m *mirrorScreen) writeRawOSC(seq []byte) {
	if len(seq) == 0 {
		return
	}
	cp := append([]byte(nil), seq...)
	op := clientCtrlOp{kind: clientCtrlRawOSC, data: cp}
	for _, c := range m.clients {
		c.enqueueCtrl(op)
	}
}

func (m *mirrorScreen) anyClientASCII() bool {
	for _, c := range m.clients {
		if c.ascii {
			return true
		}
	}
	return false
}

func (m *mirrorScreen) disconnectedIDs() []uint64 {
	var ids []uint64
	for _, c := range m.clients {
		if c.remoteTTY == nil {
			continue
		}
		select {
		case <-c.remoteTTY.Disconnected():
			ids = append(ids, c.id)
		default:
		}
	}
	return ids
}

func pollClientEvents(id uint64, scr tcell.Screen, rtty *daemon.RemoteTty, out chan<- clientEvent, stop <-chan struct{}, done chan<- struct{}) {
	defer close(done)
	var discCh <-chan struct{}
	if rtty != nil {
		discCh = rtty.Disconnected()
	}
	evQ := scr.EventQ()
	for {
		select {
		case <-stop:
			return
		case <-discCh:
			select {
			case out <- clientEvent{clientID: id, closed: true}:
			case <-stop:
			}
			return
		case ev, ok := <-evQ:
			if !ok || ev == nil {
				select {
				case out <- clientEvent{clientID: id, closed: true}:
				case <-stop:
				}
				return
			}
			select {
			case out <- clientEvent{clientID: id, ev: ev}:
			case <-stop:
			}
		}
	}
}

func finalizeAttachedClient(c *attachedClient, reason, message string) {
	if c == nil {
		return
	}
	if c.stopPoll != nil {
		close(c.stopPoll)
	}
	if c.colorTTY != nil {
		c.colorTTY.SetOnChange(nil)
	}
	if c.remoteTTY != nil {
		notice := daemon.DetachPayload{Reason: reason, Message: message}
		if c.switchRoot != "" && reason == daemon.DetachBackground {
			notice = daemon.DetachPayload{Reason: daemon.DetachProject, ProjectRoot: c.switchRoot}
			if c.view != nil {
				notice.ProjectView = c.view.projectView()
				notice.ViewWorkspace = c.view.wsID
				notice.ViewTab = c.view.tabByWS[c.view.wsID]
			}
		}
		c.remoteTTY.SetDetachPayload(notice)
		deadline := 300 * time.Millisecond
		if reason == daemon.DetachDisconnect {
			deadline = 150 * time.Millisecond
		}
		_ = c.remoteTTY.SetWriteDeadline(time.Now().Add(deadline))
	}
	// Stop renderLoop BEFORE calling c.screen.Fini() so c.screen stays single-owned.
	c.stopRenderLoop()
	if c.colorTTY != nil {
		c.colorTTY.SetOnChange(nil)
		c.colorTTY.DisableColorSchemeNotifications()
	}
	if c.screen != nil {
		c.screen.Fini()
	}
	if c.remoteTTY != nil {
		_ = c.remoteTTY.Close()
	}
	if c.pollDone != nil {
		<-c.pollDone
	}
}

func (a *App) detachNoticeText(reason string, remaining int) string {
	id := ""
	if a.daemon != nil {
		id = a.daemon.ID()
	}
	root := ""
	if a.mgr != nil {
		root = a.mgr.Root()
	}
	label := "dodo daemon"
	if id != "" {
		label += " " + id
	}
	switch reason {
	case daemon.DetachBackground:
		if remaining > 0 {
			if root != "" {
				return fmt.Sprintf("Detached from %s (%s; %d other terminal(s) still attached). Reattach with 'dodo', inspect with 'dodo --list-daemons', stop with 'dodo --kill-daemon'.", label, root, remaining)
			}
			return fmt.Sprintf("Detached from %s (%d other terminal(s) still attached). Reattach with 'dodo', inspect with 'dodo --list-daemons', stop with 'dodo --kill-daemon'.", label, remaining)
		}
		if root != "" {
			return fmt.Sprintf("Detached from %s (still running in background for %s). Reattach with 'dodo', inspect with 'dodo --list-daemons', stop with 'dodo --kill-daemon'.", label, root)
		}
		return fmt.Sprintf("Detached from %s (still running in background). Reattach with 'dodo', inspect with 'dodo --list-daemons', stop with 'dodo --kill-daemon'.", label)
	case daemon.DetachShutdown:
		if id != "" && root != "" {
			return fmt.Sprintf("Dodo daemon %s stopped (%s).", id, root)
		}
		if id != "" {
			return fmt.Sprintf("Dodo daemon %s stopped.", id)
		}
		if root != "" {
			return fmt.Sprintf("Dodo daemon stopped (%s).", root)
		}
		return "Dodo daemon stopped."
	default:
		return ""
	}
}
