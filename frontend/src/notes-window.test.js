import { beforeEach, describe, expect, it, vi } from 'vitest';

const initTerminalPopupMenuMock = vi.fn();
const cancelNotesDocumentMoveMock = vi.fn();

vi.mock('./popup_menu.js', () => ({
    initTerminalPopupMenu: initTerminalPopupMenuMock,
}));

vi.mock('./wails-bindings.js', () => ({
    CancelNotesDocumentMove: cancelNotesDocumentMoveMock,
}));

vi.mock('./notes.js', () => ({}));

describe('detached Notes window bootstrap', () => {
    beforeEach(() => {
        vi.resetModules();
        initTerminalPopupMenuMock.mockReset();
        cancelNotesDocumentMoveMock.mockReset();
        document.body.innerHTML = '<div id="notes-pane"></div>';
        const bootstrap = {
            id: 'notes-window-1',
            path: '$NOTES/readme.md',
            context: {
                projectRoot: '',
                globalNotes: '',
                userNotes: '',
                groupName: '',
            },
        };
        window.history.replaceState({}, '', `/?bootstrap=${encodeURIComponent(JSON.stringify(bootstrap))}`);
    });

    it('initializes the shared popup menu for the detached Notes window', async () => {
        await import('./notes-window.js');

        expect(initTerminalPopupMenuMock).toHaveBeenCalledOnce();
        expect(initTerminalPopupMenuMock).toHaveBeenCalledWith(document.body, { localOnly: true });
    });
});
