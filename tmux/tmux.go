package tmux

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/creack/pty"
	"github.com/lmorg/ttyphoon/config"
	"github.com/lmorg/ttyphoon/debug"
	"github.com/lmorg/ttyphoon/types"
	"github.com/lmorg/ttyphoon/utils/exit"
	"github.com/lmorg/ttyphoon/utils/octal"
)

/*
	Reference documentation used:
	- tmux man page: https://man.openbsd.org/tmux#CONTROL_MODE

	*** Control Mode: ***

	tmux offers a textual interface called control mode. This allows applications to communicate with tmux using a simple text-only protocol.

	In control mode, a client sends tmux commands or command sequences terminated by newlines on standard input. Each command will produce one block of output on standard output. An output block consists of a %begin line followed by the output (which may be empty). The output block ends with a %end or %error. %begin and matching %end or %error have three arguments: an integer time (as seconds from epoch), command number and flags (currently not used). For example:

	%begin 1363006971 2 1
	0: ksh* (1 panes) [80x24] [layout b25f,80x24,0,0,2] @2 (active)
	%end 1363006971 2 1

	The refresh-client -C command may be used to set the size of a client in control mode.

	In control mode, tmux outputs notifications. A notification will never occur inside an output block.

	The following notifications are defined:

	%client-detached client
		The client has detached.
	%client-session-changed client session-id name
		The client is now attached to the session with ID session-id, which is named name.
	%config-error error
		An error has happened in a configuration file.
	%continue pane-id
		The pane has been continued after being paused (if the pause-after flag is set, see refresh-client -A).
	%exit [reason]
		The tmux client is exiting immediately, either because it is not attached to any session or an error occurred. If present, reason describes why the client exited.
	%extended-output pane-id age ... : value
		New form of %output sent when the pause-after flag is set. age is the time in milliseconds for which tmux had buffered the output before it was sent. Any subsequent arguments up until a single ‘:’ are for future use and should be ignored.
	%layout-change window-id window-layout window-visible-layout window-flags
		The layout of a window with ID window-id changed. The new layout is window-layout. The window's visible layout is window-visible-layout and the window flags are window-flags.
	%message message
		A message sent with the display-message command.
	%output pane-id value
		A window pane produced output. value escapes non-printable characters and backslash as octal \xxx.
	%pane-mode-changed pane-id
		The pane with ID pane-id has changed mode.
	%paste-buffer-changed name
		Paste buffer name has been changed.
	%paste-buffer-deleted name
		Paste buffer name has been deleted.
	%pause pane-id
		The pane has been paused (if the pause-after flag is set).
	%session-changed session-id name
		The client is now attached to the session with ID session-id, which is named name.
	%session-renamed name
		The current session was renamed to name.
	%session-window-changed session-id window-id
		The session with ID session-id changed its active window to the window with ID window-id.
	%sessions-changed
		A session was created or destroyed.
	%subscription-changed name session-id window-id window-index pane-id ... : value
		The value of the format associated with subscription name has changed to value. See refresh-client -B. Any arguments after pane-id up until a single ‘:’ are for future use and should be ignored.
	%unlinked-window-add window-id
		The window with ID window-id was created but is not linked to the current session.
	%unlinked-window-close window-id
		The window with ID window-id, which is not linked to the current session, was closed.
	%unlinked-window-renamed window-id
		The window with ID window-id, which is not linked to the current session, was renamed.
	%window-add window-id
		The window with ID window-id was linked to the current session.
	%window-close window-id
		The window with ID window-id closed.
	%window-pane-changed window-id pane-id
		The active pane in the window with ID window-id changed to the pane with ID pane-id.
	%window-renamed window-id name
		The window with ID window-id was renamed to name.
		All the notifications listed in the CONTROL MODE section are hooks (without any arguments), except %exit. The following additional hooks are available:
*/

var (
	_RESP_OUTPUT = "%output"
	_RESP_BEGIN  = "%begin"
	_RESP_END    = "%end"
	_RESP_ERROR  = "%error"

	_RESP_CLIENT_DETACHED         = "%client-detached"
	_RESP_CLIENT_SESSION_CHANGED  = "%client-session-changed"
	_RESP_CONFIG_ERROR            = "%config-error"
	_RESP_CONTINUE                = "%continue"
	_RESP_EXIT                    = "%exit"
	_RESP_EXTENDED_OUTPUT         = "%extended-output"
	_RESP_LAYOUT_CHANGE           = "%layout-change"
	_RESP_MESSAGE                 = "%message"
	_RESP_PANE_MODE_CHANGED       = "%pane-mode-changed"
	_RESP_PASTE_BUFFER_CHANGED    = "%paste-buffer-changed"
	_RESP_PASTE_BUFFER_DELETED    = "%paste-buffer-deleted"
	_RESP_PAUSE                   = "%pause"
	_RESP_SESSION_CHANGED         = "%session-changed"
	_RESP_SESSION_RENAMED         = "%session-renamed"
	_RESP_SESSION_WINDOW_CHANGED  = "%session-window-changed"
	_RESP_SESSIONS_CHANGED        = "%sessions-changed"
	_RESP_SUBSCRIPTION_CHANGED    = "%subscription-changed"
	_RESP_UNLINKED_WINDOW_ADD     = "%unlinked-window-add"
	_RESP_UNLINKED_WINDOW_CLOSE   = "%unlinked-window-close"
	_RESP_UNLINKED_WINDOW_RENAMED = "%unlinked-window-renamed"
	_RESP_WINDOW_ADD              = "%window-add"
	_RESP_WINDOW_CLOSE            = "%window-close"
	_RESP_WINDOW_PANE_CHANGED     = "%window-pane-changed"
	_RESP_WINDOW_RENAMED          = "%window-renamed"
)

const (
	// tmux control mode responses are near instant, so anything slower means the
	// control channel is wedged rather than busy.
	tmuxCommandTimeout = 5 * time.Second

	// %output lines are octal-escaped, so one byte of pane output can become four
	// characters. tmux flushes a large backlog after the system wakes from sleep.
	tmuxMaxLineLength = 16 << 20
)

type Tmux struct {
	cmd   *exec.Cmd
	tty   *os.File
	resp  chan *tmuxResponseT
	_resp *tmuxResponseT
	wins  windowMap //map[string]*WindowT
	panes paneMap   //map[string]*PaneT

	allowExit bool

	appWindow             *types.AppWindowTerms
	activeWindow          *WindowT
	renderer              types.Renderer
	initialEnvVars        map[string]string
	restorePaneContext    bool
	attachContextReady    chan struct{}
	attachContextOnce     sync.Once
	attachPaneContextKeys map[string]bool

	pendingPaneStateMu sync.Mutex
	pendingPaneState   map[string]paneStartupState

	paneCreationMu sync.Mutex

	limiter            sync.Mutex
	readerDead         atomic.Bool
	privateEnvironment atomic.Bool
	prefixTtl          time.Time

	layoutRefreshMu      sync.Mutex
	layoutRefreshRunning bool
	layoutRefreshPending bool

	pendingPaneOutputMu sync.Mutex
	pendingPaneOutput   map[string]pendingPaneOutputT

	interactiveActionMu sync.Mutex
	interactiveActions  map[string]interactiveActionEntry
}

type tmuxResponseT struct {
	Message [][]byte
	IsErr   bool
}

type paneStartupState struct {
	workingDirectory string
	environment      map[string]string
}

type pendingPaneOutputT struct {
	chunks       [][]byte
	initializing bool
}

const (
	START_ATTACH_SESSION = "attach-session"
	START_NEW_SESSION    = "new-session"
)

func sessionCommand(startCommand string) *exec.Cmd {
	args := []string{"-CC"}
	if config.Config.Terminal.OSC8Hyperlinks {
		args = append(args, "-T", "hyperlinks")
	}
	return exec.Command("tmux", append(args, startCommand)...)
}

func NewStartSession(renderer types.Renderer, size *types.XY, startCommand string) (*Tmux, error) {
	debug.Log(startCommand)
	initialEnvironment := config.SetEnv()
	tmux := &Tmux{
		resp:              make(chan *tmuxResponseT, 1),
		wins:              newWindowMap(),
		panes:             newPaneMap(),
		renderer:          renderer,
		pendingPaneOutput: make(map[string]pendingPaneOutputT),
		initialEnvVars:    environmentMap(initialEnvironment),
		pendingPaneState:  make(map[string]paneStartupState),
	}
	tmux.restorePaneContext = startCommand == START_ATTACH_SESSION && config.Config.Tmux.RestorePaneContext
	if tmux.restorePaneContext {
		tmux.attachContextReady = make(chan struct{})
		defer tmux.signalAttachContextReady()
	}

	var err error
	debug.Log("tmux tty Start()... ")
	tmux._resp = new(tmuxResponseT)
	tmux.cmd = sessionCommand(startCommand)
	tmux.cmd.Env = initialEnvironment
	tmux.tty, err = pty.Start(tmux.cmd)
	debug.Log(fmt.Sprintf("tmux tty Start() err == %v", err))
	if err != nil {
		return nil, err
	}

	// Discard the following because it's just setting mode:
	//    \u001bP1000p
	debug.Log("tmux tty Read()...")
	_, err = tmux.tty.Read(make([]byte, 7))
	debug.Log(fmt.Sprintf("tmux tty Read() err == %v", err))
	if err != nil {
		return nil, err
	}

	go func() {
		scanner := bufio.NewScanner(tmux.tty)
		scanner.Buffer(make([]byte, 0, bufio.MaxScanTokenSize), tmuxMaxLineLength)

		for scanner.Scan() {
			b := scanner.Bytes()
			if !tmux.privateEnvironment.Load() {
				debug.Log(b)
			}

			prefix := bytes.SplitN(b, []byte{' '}, 2)

			fn, ok := tmuxCommandMap[string(prefix[0])]
			if ok {
				fn(tmux, b)
			} else {
				_respDefault(tmux, b)
			}
		}

		scanErr := scanner.Err()
		debug.Log(fmt.Sprintf("tmux reader loop exited: %v", scanErr))
		tmux.readerDead.Store(true)
		tmux.cancelAllInteractiveActions(errors.New("tmux control channel closed"))

		if scanErr != nil && tmux.renderer != nil {
			tmux.renderer.DisplayNotification(types.NOTIFY_ERROR,
				fmt.Sprintf("tmux control channel lost: %v", scanErr))
		}

		// Unblock whoever is waiting on a response that can no longer arrive.
		select {
		case tmux.resp <- &tmuxResponseT{IsErr: true, Message: [][]byte{[]byte("tmux control channel closed")}}:
		default:
		}
	}()

	var startMessage *tmuxResponseT
	select {
	case startMessage = <-tmux.resp:
	case <-time.After(tmuxCommandTimeout):
		return nil, fmt.Errorf("timed out after %s waiting for tmux to start", tmuxCommandTimeout)
	}

	if startMessage.IsErr {
		err := errors.New(string(bytes.Join(startMessage.Message, []byte(": "))))
		return nil, err
	}

	tmux.allowExit = true

	err = tmux.initSession(renderer, size)
	if err != nil {
		return nil, err
	}

	return tmux, nil
}

func environmentMap(entries []string) map[string]string {
	environment := make(map[string]string, len(entries))
	for _, entry := range entries {
		name, value, ok := strings.Cut(entry, "=")
		if ok && name != "" {
			environment[name] = value
		}
	}
	return environment
}

func cloneEnvironment(environment map[string]string) map[string]string {
	clone := make(map[string]string, len(environment))
	for name, value := range environment {
		clone[name] = value
	}
	return clone
}

func (tmux *Tmux) seedPaneStartupState(paneID, workingDirectory string, environment map[string]string) {
	if paneID == "" {
		return
	}
	seed := paneStartupState{
		workingDirectory: workingDirectory,
		environment:      cloneEnvironment(environment),
	}
	tmux.pendingPaneStateMu.Lock()
	if tmux.pendingPaneState == nil {
		tmux.pendingPaneState = make(map[string]paneStartupState)
	}
	tmux.pendingPaneState[paneID] = seed
	tmux.pendingPaneStateMu.Unlock()

	if pane := tmux.panes.Get(paneID); pane != nil {
		pane.setStartupState(seed)
		tmux.pendingPaneStateMu.Lock()
		delete(tmux.pendingPaneState, paneID)
		tmux.pendingPaneStateMu.Unlock()
	}
}

var tmuxCommandMap = map[string]func(*Tmux, []byte){
	_RESP_OUTPUT:  _respOutput,
	_RESP_BEGIN:   _respBegin,
	_RESP_END:     _respEnd,
	_RESP_ERROR:   _respError,
	_RESP_MESSAGE: _respMessage,

	_RESP_CLIENT_DETACHED:         __respIgnored,
	_RESP_CLIENT_SESSION_CHANGED:  __respIgnored,
	_RESP_CONFIG_ERROR:            _respConfigError,
	_RESP_CONTINUE:                __respIgnored,
	_RESP_EXIT:                    _respExit,
	_RESP_LAYOUT_CHANGE:           _respLayoutChange,
	_RESP_EXTENDED_OUTPUT:         _respExtendedOutput,
	_RESP_PANE_MODE_CHANGED:       __respIgnored,
	_RESP_PASTE_BUFFER_CHANGED:    __respIgnored,
	_RESP_PASTE_BUFFER_DELETED:    __respIgnored,
	_RESP_PAUSE:                   __respIgnored,
	_RESP_SESSION_CHANGED:         __respIgnored,
	_RESP_SESSION_RENAMED:         _respSessionRenamed,
	_RESP_SESSION_WINDOW_CHANGED:  _respSessionWindowChanged,
	_RESP_SESSIONS_CHANGED:        __respIgnored,
	_RESP_SUBSCRIPTION_CHANGED:    __respIgnored,
	_RESP_UNLINKED_WINDOW_ADD:     __respIgnored,
	_RESP_UNLINKED_WINDOW_CLOSE:   __respIgnored,
	_RESP_UNLINKED_WINDOW_RENAMED: __respIgnored,
	_RESP_WINDOW_ADD:              _respWindowAdd,
	_RESP_WINDOW_CLOSE:            _respWindowClose,
	_RESP_WINDOW_PANE_CHANGED:     _respWindowPaneChanged,
	_RESP_WINDOW_RENAMED:          _respWindowRenamed,
}

func _respOutput(tmux *Tmux, b []byte) {
	params := bytes.SplitN(b, []byte{' '}, 3)
	if len(params) != 3 {
		debug.Log(fmt.Sprintf("invalid tmux output notification: %q", b))
		return
	}

	paneId := string(params[1])
	chunk := octal.Unescape(params[2])
	if !tmux.queuePaneOutput(paneId, chunk) {
		return
	}

	go func() {
		err := tmux.updatePaneInfo(paneId)
		pane := tmux.panes.Get(paneId)
		if err == nil && pane == nil {
			err = fmt.Errorf("pane not found: %s", paneId)
		}

		tmux.finishPendingPaneOutput(paneId, pane, err)
	}()
}

func (tmux *Tmux) queuePaneOutput(paneId string, chunk []byte) bool {
	tmux.pendingPaneOutputMu.Lock()
	defer tmux.pendingPaneOutputMu.Unlock()

	if tmux.pendingPaneOutput == nil {
		tmux.pendingPaneOutput = make(map[string]pendingPaneOutputT)
	}

	chunk = bytes.Clone(chunk)
	if pending, ok := tmux.pendingPaneOutput[paneId]; ok {
		pending.chunks = append(pending.chunks, chunk)
		retry := !pending.initializing
		pending.initializing = true
		tmux.pendingPaneOutput[paneId] = pending
		return retry
	}

	if pane := tmux.panes.Get(paneId); pane != nil {
		pane.buf.Write(chunk)
		return false
	}

	tmux.pendingPaneOutput[paneId] = pendingPaneOutputT{
		chunks:       [][]byte{chunk},
		initializing: true,
	}
	return true
}

func (tmux *Tmux) finishPendingPaneOutput(paneId string, pane *PaneT, initErr error) {
	if initErr == nil && pane != nil {
		tmux.flushPendingPaneOutput(paneId, pane)
	} else {
		tmux.pendingPaneOutputMu.Lock()
		if pending, ok := tmux.pendingPaneOutput[paneId]; ok {
			pending.initializing = false
			tmux.pendingPaneOutput[paneId] = pending
			log.Printf("[debug] tmux: pane %s initialization failed; retaining %d queued output chunks: %v", paneId, len(pending.chunks), initErr)
		}
		tmux.pendingPaneOutputMu.Unlock()
	}

	if initErr != nil && tmux.renderer != nil {
		tmux.renderer.DisplayNotification(types.NOTIFY_ERROR, initErr.Error())
	}
	if initErr == nil && pane != nil && tmux.renderer != nil {
		tmux.renderer.RefreshWindowList()
	}
}

func (tmux *Tmux) flushPendingPaneOutput(paneId string, pane *PaneT) {
	tmux.pendingPaneOutputMu.Lock()
	pending, ok := tmux.pendingPaneOutput[paneId]
	if ok {
		for _, chunk := range pending.chunks {
			pane.buf.Write(chunk)
		}
		delete(tmux.pendingPaneOutput, paneId)
	}
	tmux.pendingPaneOutputMu.Unlock()
	if ok {
		log.Printf("[debug] tmux: flushed %d queued output chunks to pane %s", len(pending.chunks), paneId)
	}
}

func _respExtendedOutput(tmux *Tmux, b []byte) {
	panic(_RESP_EXTENDED_OUTPUT)
}

func _respMessage(tmux *Tmux, b []byte) {
	msg := string(b[len(_RESP_MESSAGE)+1:])
	if msg == _PANE_EXITED {
		go func() { errToNotification(tmux.renderer, tmux.paneExited()) }()
		return
	}

	tmux.renderer.DisplayNotification(types.NOTIFY_INFO, msg)
}

func _respWindowAdd(tmux *Tmux, b []byte) {
	params := bytes.SplitN(b, []byte{' '}, 2)
	winId := string(params[1])
	go func() {
		tmux.newWindow(winId, types.CALLER__respWindowAdd)
		tmux.renderer.RefreshWindowList()
	}()
}

func _respWindowRenamed(tmux *Tmux, b []byte) {
	params := bytes.SplitN(b, []byte{' '}, 3)
	win := tmux.wins.Get(string(params[1]))
	if win == nil {
		debug.Log("No window to rename with Id: " + string(params[1]))
		return
	}

	win.name = string(params[2])

	go tmux.renderer.RefreshWindowList()
}

func _respWindowPaneChanged(tmux *Tmux, b []byte) {
	params := bytes.SplitN(b, []byte{' '}, 3)
	go func() {
		errToNotification(tmux.renderer, tmux.updatePaneInfo(string(params[2])))
		tmux.renderer.RefreshWindowList()
	}()
}

func _respLayoutChange(tmux *Tmux, _ []byte) {
	tmux.layoutRefreshMu.Lock()
	if tmux.layoutRefreshRunning {
		tmux.layoutRefreshPending = true
		tmux.layoutRefreshMu.Unlock()
		return
	}
	tmux.layoutRefreshRunning = true
	tmux.layoutRefreshMu.Unlock()
	go func() {
		for {
			tmux.renderer.RefreshWindowList()
			tmux.layoutRefreshMu.Lock()
			if tmux.layoutRefreshPending {
				tmux.layoutRefreshPending = false
				tmux.layoutRefreshMu.Unlock()
				continue
			}
			tmux.layoutRefreshRunning = false
			tmux.layoutRefreshMu.Unlock()
			return
		}
	}()
}

func _respWindowClose(tmux *Tmux, b []byte) {
	params := bytes.Fields(b)
	if len(params) != 2 {
		tmux.renderer.DisplayNotification(types.NOTIFY_ERROR, fmt.Sprintf("Invalid tmux window-close notification: %q", b))
		return
	}
	winID := string(params[1])
	go func() {
		tmux.CloseWindow(winID)
		tmux.renderer.RefreshWindowList()
	}()
}

func _respExit(tmux *Tmux, b []byte) {
	if tmux.allowExit {
		exit.Exit(0)
	}
}

func _respBegin(tmux *Tmux, b []byte) {
	tmux._resp = new(tmuxResponseT)
}

func _respEnd(tmux *Tmux, b []byte) {
	select {
	case tmux.resp <- tmux._resp:
	default:
		// No caller is waiting; dropping beats parking the reader goroutine.
		debug.Log("discarding unsolicited tmux response block")
	}
}

func _respError(tmux *Tmux, b []byte) {
	tmux._resp.IsErr = true
	_respEnd(tmux, b)
}

func _respConfigError(tmux *Tmux, b []byte) {
	tmux.renderer.DisplayNotification(types.NOTIFY_ERROR, string(b))
}

func _respSessionRenamed(tmux *Tmux, b []byte) {
	//tmux.renderer.DisplayNotification(types.NOTIFY_DEBUG, string(b))
	_respSessionWindowChanged(tmux, b)
}

func _respSessionWindowChanged(tmux *Tmux, b []byte) {
	params := bytes.SplitN(b, []byte{' '}, 3)
	go func() {
		windowID := string(params[2])
		tmux.updateWinInfo(windowID)
		if tmux.activeWindow != nil {
			tmux.activeWindow.active = false
		}
		if win := tmux.wins.Get(windowID); win != nil {
			tmux.activeWindow = win
			win.active = true
		}
		tmux.renderer.RefreshWindowList()
	}()
}

func _respDefault(tmux *Tmux, b []byte) {
	message := make([]byte, len(b))
	copy(message, b)
	tmux._resp.Message = append(tmux._resp.Message, message)
	//tmux._resp.Message = append(tmux._resp.Message, b)
}

func __respIgnored(tmux *Tmux, b []byte) {
	// do nothing
	if !tmux.privateEnvironment.Load() {
		debug.Log(b)
	}
}

func __respPanic(tmux *Tmux, b []byte) {
	// this is used for debugging
	panic(string(b))
}

func errToNotification(renderer types.Renderer, err error) {
	if err != nil {
		renderer.DisplayNotification(types.NOTIFY_ERROR, err.Error())
	}
}
