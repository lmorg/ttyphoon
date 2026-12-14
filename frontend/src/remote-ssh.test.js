import { beforeEach, describe, expect, it, vi } from 'vitest';

const eventsOn = vi.fn();
const respond = vi.fn(() => Promise.resolve());
const respondWithUser = vi.fn(() => Promise.resolve());

vi.mock('./wails-runtime.js', () => ({ EventsOn: eventsOn }));
vi.mock('./wails-bindings.js', () => ({ RemoteSSHRespond: respond, RemoteSSHRespondWithUser: respondWithUser }));

describe('SSH prompts', () => {
    let handlers;

    beforeEach(async () => {
        document.body.innerHTML = '';
        vi.resetModules();
        eventsOn.mockReset();
        respond.mockReset().mockResolvedValue();
        respondWithUser.mockReset().mockResolvedValue();
        window.ttyphoonInputboxOpen = false;
        window.ttyphoonRemoteSSHPromptOpen = false;
        window.terminalFocusedState = true;
        delete window.ttyphoonSetTerminalFocusState;
        const { initRemoteSSH } = await import('./remote-ssh.js');
        initRemoteSSH();
        handlers = Object.fromEntries(eventsOn.mock.calls);
    });

    it('shows connection details and submits approval without a secret', async () => {
        handlers.remoteSSHPrompt({
            id: 'one', kind: 'approval', user: 'alice', address: '192.0.2.1', port: 22, host: 'server',
        });
        expect(document.querySelector('.remote-ssh-message').textContent).toContain('alice@192.0.2.1:22 (server)');
        expect(document.querySelector('.remote-ssh-secret').hidden).toBe(true);
        document.querySelector('.remote-ssh-overlay .inputbox-ok').click();
        await vi.waitFor(() => expect(respond).toHaveBeenCalledWith('one', '', true));
        await vi.waitFor(() => expect(document.querySelector('.remote-ssh-overlay').hidden).toBe(true));
        expect(window.terminalFocusedState).toBe(true);
    });

    it('uses a cleared password input and displays the prompt as text', async () => {
        handlers.remoteSSHPrompt({
            id: 'two', kind: 'secret', user: 'alice', address: 'server', port: 22, host: 'server',
            message: '<img src=x onerror=alert(1)> Password:',
        });
        const input = document.querySelector('.remote-ssh-secret');
        expect(input.type).toBe('password');
        expect(input.hidden).toBe(false);
        expect(document.querySelector('.remote-ssh-message img')).toBeNull();
        input.value = 'test-secret';
        document.querySelector('.remote-ssh-overlay .inputbox-ok').click();
        expect(input.value).toBe('');
        await vi.waitFor(() => expect(respond).toHaveBeenCalledWith('two', 'test-secret', true));
    });

    it('prefills the username and submits an edited username with the password', async () => {
        handlers.remoteSSHPrompt({
            id: 'user-password', kind: 'secret', user: 'assumed-user', address: 'server',
            port: 22, host: 'server', message: 'Password:', changeUser: true,
        });
        const user = document.querySelector('.remote-ssh-user');
        const password = document.querySelector('.remote-ssh-secret');
        expect(document.querySelector('.remote-ssh-user-label').hidden).toBe(false);
        expect(user.labels[0].querySelector('span').textContent).toBe('Username');
        expect(password.labels[0].querySelector('span').textContent).toBe('Password');
        expect(password.labels[0].classList.contains('remote-ssh-field')).toBe(true);
        expect(password.getAttribute('aria-label')).toBe('Password');
        expect(document.querySelector('.remote-ssh-message').textContent).toBe('assumed-user@server:22 (server)');
        expect(user.value).toBe('assumed-user');
        user.value = 'actual-user';
        password.value = 'test-secret';
        document.querySelector('.remote-ssh-overlay .inputbox-ok').click();
        expect(password.value).toBe('');
        await vi.waitFor(() => expect(respondWithUser).toHaveBeenCalledWith('user-password', 'actual-user', 'test-secret', true));
        await vi.waitFor(() => expect(document.querySelector('.remote-ssh-overlay').hidden).toBe(true));
        expect(user.value).toBe('');
        expect(respond).not.toHaveBeenCalled();
    });

    it('rejects an empty username without submitting or clearing the password', () => {
        handlers.remoteSSHPrompt({
            id: 'invalid-user', kind: 'secret', user: 'assumed-user', changeUser: true,
        });

        const user = document.querySelector('.remote-ssh-user');
        const password = document.querySelector('.remote-ssh-secret');
        user.value = '';
        password.value = 'test-secret';
        document.querySelector('.remote-ssh-overlay .inputbox-ok').click();
        expect(respondWithUser).not.toHaveBeenCalled();
        expect(password.value).toBe('test-secret');
        expect(document.querySelector('.remote-ssh-error').hidden).toBe(false);
        expect(document.activeElement).toBe(user);
        user.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab', bubbles: true }));
        expect(document.activeElement).toBe(password);
    });

    it('preserves the original message and single input for key passphrases', () => {
        const message = 'Enter passphrase for key "/home/alice/.ssh/id_ed25519":';
        handlers.remoteSSHPrompt({
            id: 'key-passphrase', kind: 'secret', user: 'alice', address: 'server',
            port: 22, host: 'server', message,
        });
        expect(document.querySelector('.remote-ssh-message').textContent).toContain(message);
        expect(document.querySelector('.remote-ssh-user-label').hidden).toBe(true);
        expect(document.querySelector('.remote-ssh-secret-caption').hidden).toBe(true);
        expect(document.querySelector('.remote-ssh-secret-label').hidden).toBe(false);
        expect(document.querySelector('.remote-ssh-secret').hidden).toBe(false);
    });

    it('cancels username/password entry without sending the password', async () => {
        handlers.remoteSSHPrompt({
            id: 'cancel-user', kind: 'secret', user: 'assumed-user', changeUser: true,
        });
        const password = document.querySelector('.remote-ssh-secret');
        password.value = 'test-secret';
        document.querySelector('.remote-ssh-overlay .inputbox-cancel').click();
        await vi.waitFor(() => expect(respondWithUser).toHaveBeenCalledWith('cancel-user', 'assumed-user', '', false));
        expect(password.value).toBe('');
    });

    it('closes cancelled prompts without submitting their contents', () => {
        handlers.remoteSSHPrompt({ id: 'three', kind: 'secret', user: 'u', address: 'h', port: 22, host: 'h' });
        const input = document.querySelector('.remote-ssh-secret');
        input.value = 'test-secret';
        handlers.remoteSSHPromptCancel('three');
        expect(input.value).toBe('');
        expect(respond).not.toHaveBeenCalled();
        expect(document.querySelector('.remote-ssh-overlay').hidden).toBe(true);
    });

    it('keeps keyboard focus inside the prompt', () => {
        const outside = document.createElement('button');
        document.body.appendChild(outside);
        handlers.remoteSSHPrompt({ id: 'four', kind: 'secret', user: 'u', address: 'h', port: 22, host: 'h' });
        const input = document.querySelector('.remote-ssh-secret');
        const cancel = document.querySelector('.remote-ssh-overlay .inputbox-cancel');
        outside.focus();
        expect(document.activeElement).toBe(input);
        input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab', shiftKey: true, bubbles: true }));
        expect(document.activeElement).toBe(cancel);
    });

    it('waits for an existing input box before opening', async () => {
        window.ttyphoonInputboxOpen = true;
        handlers.remoteSSHPrompt({ id: 'five', kind: 'approval', user: 'u', address: 'h', port: 22, host: 'h' });
        expect(document.querySelector('.remote-ssh-overlay').hidden).toBe(true);
        window.ttyphoonInputboxOpen = false;
        await vi.waitFor(() => expect(document.querySelector('.remote-ssh-overlay').hidden).toBe(false));
        handlers.remoteSSHPromptCancel('five');
    });
});
