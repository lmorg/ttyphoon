import { RemoteSSHRespond, RemoteSSHRespondWithUser } from './wails-bindings.js';
import { EventsOn } from './wails-runtime.js';
import { disableNativeTextAssistance } from './text-input.js';
import './inputbox.css';
import './remote-ssh.css';

export function initRemoteSSH() {
    const overlay = document.createElement('div');
    overlay.className = 'inputbox-overlay remote-ssh-overlay';
    overlay.hidden = true;
    overlay.innerHTML = `
        <div class="inputbox-dialog" role="dialog" aria-modal="true" aria-labelledby="remote-ssh-title">
            <div class="inputbox-title"><h3 id="remote-ssh-title"></h3></div>
            <div class="inputbox-confirmation-message remote-ssh-message"></div>
            <label class="remote-ssh-field remote-ssh-user-label" hidden><span>Username</span>
                <input class="inputbox-input remote-ssh-user" type="text" autocomplete="off" spellcheck="false">
            </label>
            <label class="remote-ssh-secret-label" hidden>
                <span class="remote-ssh-secret-caption" hidden>Password</span>
                <input class="inputbox-input remote-ssh-secret" type="password" autocomplete="off" aria-label="Password or passphrase" hidden>
            </label>
            <div class="remote-ssh-error" role="alert" hidden></div>
            <div class="inputbox-buttons">
                <button type="button" class="inputbox-btn inputbox-ok">Continue</button>
                <button type="button" class="inputbox-btn inputbox-cancel">Cancel</button>
            </div>
        </div>`;
    document.body.appendChild(overlay);
    const title = overlay.querySelector('#remote-ssh-title');
    const message = overlay.querySelector('.remote-ssh-message');
    const input = overlay.querySelector('.remote-ssh-secret');
    const secretLabel = overlay.querySelector('.remote-ssh-secret-label');
    const secretCaption = overlay.querySelector('.remote-ssh-secret-caption');
    const userLabel = overlay.querySelector('.remote-ssh-user-label');
    const userInput = overlay.querySelector('.remote-ssh-user');
    const error = overlay.querySelector('.remote-ssh-error');
    const accept = overlay.querySelector('.inputbox-ok');
    const cancel = overlay.querySelector('.inputbox-cancel');
    disableNativeTextAssistance(input);
    disableNativeTextAssistance(userInput);
    let active = null;
    let waiting = null;
    let waitTimer = null;
    let previousFocus = false;
    let submitting = false;

    function setTerminalFocus(focused) {
        if (typeof window.ttyphoonSetTerminalFocusState === 'function') {
            window.ttyphoonSetTerminalFocusState(focused, { focusVisible: false, force: true });
        } else {
            window.terminalFocusedState = focused;
        }
    }

    function close() {
        if (!active) return;
        input.value = '';
        userInput.value = '';
        active = null;
        submitting = false;
        overlay.hidden = true;
        window.ttyphoonRemoteSSHPromptOpen = false;
        window.ttyphoonInputboxOpen = false;
        setTerminalFocus(previousFocus);
        window.dispatchEvent(new Event('ttyphoon-remote-ssh-prompt-closed'));
    }

    async function respond(approved) {
        if (!active || submitting) return;
        const id = active.id;
        const user = userInput.value;
        if (approved && active.changeUser && (!user || /[\s\x00-\x1f\x7f]/u.test(user))) {
            error.textContent = 'Enter a username without whitespace or control characters.';
            error.hidden = false;
            userInput.focus();
            return;
        }
        const value = approved && active.kind === 'secret' ? input.value : '';
        input.value = '';
        submitting = true;
        accept.disabled = true;
        cancel.disabled = true;
        try {
            if (active.changeUser) {
                await RemoteSSHRespondWithUser(id, user, value, approved);
            } else {
                await RemoteSSHRespond(id, value, approved);
            }
            if (active?.id === id) close();
        } catch {
            if (active?.id === id) {
                submitting = false;
                accept.disabled = false;
                cancel.disabled = false;
                error.textContent = 'Could not submit the SSH prompt. Try again or cancel.';
                error.hidden = false;
                if (active.kind === 'secret') input.focus();
            }
        }
    }

    accept.addEventListener('click', () => void respond(true));
    cancel.addEventListener('click', () => void respond(false));
    overlay.addEventListener('keydown', (event) => {
        event.stopPropagation();
        if (event.key === 'Escape') {
            event.preventDefault();
            void respond(false);
        } else if (event.key === 'Enter' && (event.target === input || event.target === userInput)) {
            event.preventDefault();
            void respond(true);
        } else if (event.key === 'Tab' && !submitting) {
            event.preventDefault();
            const focusable = [...(userLabel.hidden ? [] : [userInput]), input, accept, cancel]
                .filter((element) => !element.hidden && !element.disabled);
            const index = focusable.indexOf(document.activeElement);
            const next = event.shiftKey ? (index <= 0 ? focusable.length - 1 : index - 1) :
                (index + 1) % focusable.length;
            focusable[next]?.focus();
        }
    });
    document.addEventListener('focusin', (event) => {
        if (active && !overlay.contains(event.target) && !submitting) {
            (input.hidden ? cancel : input).focus();
        }
    }, true);

    function display(request) {
        if (window.ttyphoonInputboxOpen === true || active) {
            waiting = request;
            clearTimeout(waitTimer);
            waitTimer = setTimeout(() => {
                if (waiting?.id === request.id) display(request);
            }, 100);
            return;
        }
        waiting = null;
        active = request;
        previousFocus = window.terminalFocusedState === true;
        window.ttyphoonRemoteSSHPromptOpen = true;
        window.ttyphoonInputboxOpen = true;
        setTerminalFocus(false);
        title.textContent = request.kind === 'approval' ? 'Connect over SSH' :
            request.kind === 'confirm' ? 'Confirm SSH request' : 'SSH authentication';
        const target = `${request.user}@${request.address}:${request.port} (${request.host})`;
        const passwordLogin = request.kind === 'secret' && request.changeUser === true;
        message.textContent = request.kind === 'approval'
            ? `Connect to ${target}?`
            : passwordLogin ? target : `${target}\n\n${request.message || ''}`;
        input.hidden = request.kind !== 'secret';
        secretLabel.hidden = input.hidden;
        secretLabel.classList.toggle('remote-ssh-field', passwordLogin);
        secretCaption.hidden = !passwordLogin;
        input.setAttribute('aria-label', passwordLogin ? 'Password' : 'Password or passphrase');
        userLabel.hidden = request.changeUser !== true;
        userInput.value = request.user || '';
        input.value = '';
        error.hidden = true;
        accept.disabled = false;
        cancel.disabled = false;
        accept.textContent = request.kind === 'approval' ? 'Connect' : 'Continue';
        overlay.hidden = false;
        setTimeout(() => {
            if (active?.id === request.id) (input.hidden ? cancel : input).focus();
        }, 0);
    }

    const unwrap = (payload) => Array.isArray(payload) ? payload[0] : payload;
    EventsOn('remoteSSHPrompt', (payload) => {
        const request = unwrap(payload);
        if (request?.id) display(request);
    });
    EventsOn('remoteSSHPromptCancel', (payload) => {
        const id = unwrap(payload);
        if (waiting?.id === id) {
            waiting = null;
            clearTimeout(waitTimer);
        }
        if (active?.id === id) close();
    });
    EventsOn('remoteSSHNotice', (payload) => {
        const request = unwrap(payload);
        if (!request?.message) return;
        const notice = document.createElement('div');
        notice.className = 'remote-ssh-notice';
        notice.setAttribute('role', 'status');
        notice.textContent = request.message;
        document.body.appendChild(notice);
        setTimeout(() => notice.remove(), 10000);
    });
}
