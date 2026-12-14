import './style.css';
import './app.css';
import { initTerminalPopupMenu } from './popup_menu.js';
import { CancelNotesDocumentMove } from './wails-bindings.js';

function parseBootstrap() {
    const raw = new URLSearchParams(window.location.search).get('bootstrap');
    if (!raw) {
        throw new Error('Missing Notes window bootstrap data');
    }

    const bootstrap = JSON.parse(raw);
    if (!bootstrap || typeof bootstrap !== 'object'
        || typeof bootstrap.id !== 'string' || bootstrap.id === ''
        || typeof bootstrap.path !== 'string' || bootstrap.path === ''
        || !bootstrap.context || typeof bootstrap.context !== 'object'
        || ['projectRoot', 'globalNotes', 'userNotes', 'groupName']
            .some((field) => typeof bootstrap.context[field] !== 'string')) {
        throw new Error('Invalid Notes window bootstrap data');
    }
    bootstrap.context = Object.freeze({ ...bootstrap.context });
    return Object.freeze(bootstrap);
}

try {
    window.ttyphoonNotesWindow = Object.freeze(parseBootstrap());
    window.terminalFocusedState = false;
    initTerminalPopupMenu(document.body, { localOnly: true });
    if (window.ttyphoonNotesWindow.moveToken) {
        document.getElementById('notes-pane').inert = true;
    }
    void import('./notes.js').catch((err) => {
        console.error('Failed to start Notes window:', err);
        if (window.ttyphoonNotesWindow.moveToken) {
            void CancelNotesDocumentMove(
                window.ttyphoonNotesWindow.id,
                window.ttyphoonNotesWindow.moveToken,
                err instanceof Error ? err.message : String(err),
            ).catch((cancelError) => console.error('Failed to cancel Notes move:', cancelError));
        }
        document.getElementById('notes-pane').textContent = `Failed to start Notes: ${err}`;
    });
} catch (err) {
    console.error('Failed to read Notes window bootstrap:', err);
    document.getElementById('notes-pane').textContent = `Failed to start Notes: ${err}`;
}
