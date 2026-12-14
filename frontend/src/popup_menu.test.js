import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const terminalMenuHighlightMock = vi.fn(() => Promise.resolve());
const terminalMenuSelectMock = vi.fn(() => Promise.resolve());
const terminalMenuCancelMock = vi.fn(() => Promise.resolve());
const terminalRequestRedrawMock = vi.fn(() => Promise.resolve());
const commandPaletteSelectMock = vi.fn(() => Promise.resolve());
const filterStringsMock = vi.fn((query, items) => {
    const tokens = query.toLowerCase().trim().split(/\s+/).filter(Boolean);
    const list = tokens.length === 0
        ? items
        : items.filter((item) => tokens.every((t) => item.toLowerCase().includes(t)));
    return Promise.resolve({ List: list, Error: list.length === 0 ? {} : null });
});
const eventsOnMock = vi.fn();

vi.mock('./wails-bindings.js', () => ({
    CommandPaletteSelect: commandPaletteSelectMock,
    FilterStrings: filterStringsMock,
    TerminalMenuHighlight: terminalMenuHighlightMock,
    TerminalMenuSelect: terminalMenuSelectMock,
    TerminalMenuCancel: terminalMenuCancelMock,
    TerminalRequestRedraw: terminalRequestRedrawMock,
}));

vi.mock('./wails-runtime.js', () => ({
    EventsOn: eventsOnMock,
}));

describe('popup menu hide/show transitions', () => {
    beforeEach(() => {
        document.body.innerHTML = '';

        Object.defineProperty(HTMLCanvasElement.prototype, 'getContext', {
            configurable: true,
            value: vi.fn(() => ({
                font: '',
                measureText: (text) => ({ width: String(text).length * 8 }),
            })),
        });

        eventsOnMock.mockReset();
        terminalMenuHighlightMock.mockReset();
        terminalMenuSelectMock.mockReset();
        terminalMenuCancelMock.mockReset();
        terminalRequestRedrawMock.mockReset();
        commandPaletteSelectMock.mockReset();
        filterStringsMock.mockReset();
        filterStringsMock.mockImplementation((query, items) => {
            const tokens = query.toLowerCase().trim().split(/\s+/).filter(Boolean);
            const list = tokens.length === 0
                ? items
                : items.filter((item) => tokens.every((t) => item.toLowerCase().includes(t)));
            return Promise.resolve({ List: list, Error: list.length === 0 ? {} : null });
        });
        terminalMenuHighlightMock.mockImplementation(() => Promise.resolve());
        terminalMenuSelectMock.mockImplementation(() => Promise.resolve());
        terminalMenuCancelMock.mockImplementation(() => Promise.resolve());
        terminalRequestRedrawMock.mockImplementation(() => Promise.resolve());
        commandPaletteSelectMock.mockImplementation(() => Promise.resolve());
        vi.resetModules();
    });

    afterEach(() => {
        const menu = document.getElementById('ttyphoon-listbox-menu');
        if (menu) {
            menu.dispatchEvent(new Event('animationend', { bubbles: true }));
            menu.remove();
        }
    });

    it('supports detached local menus without subscribing to main-window menu broadcasts', async () => {
        const { initTerminalPopupMenu, showLocalMenu } = await import('./popup_menu.js');
        initTerminalPopupMenu(document.body, { localOnly: true });

        expect(eventsOnMock).not.toHaveBeenCalled();
        const select = vi.fn();
        showLocalMenu({ options: ['Detached action'], x: 20, y: 30, onSelect: select });
        const row = document.querySelector('#ttyphoon-listbox-menu .tty-menu-row');
        expect(row.textContent).toContain('Detached action');
        row.click();
        expect(select).toHaveBeenCalledWith(0);
        expect(terminalMenuSelectMock).not.toHaveBeenCalled();
        expect(terminalMenuCancelMock).not.toHaveBeenCalled();
        expect(terminalMenuHighlightMock).not.toHaveBeenCalled();
    });

    it('captures keyboard navigation and selection in a detached local menu', async () => {
        const { initTerminalPopupMenu, showLocalMenu } = await import('./popup_menu.js');
        initTerminalPopupMenu(document.body, { localOnly: true });
        const select = vi.fn();
        const underlyingKeydown = vi.fn();
        document.addEventListener('keydown', underlyingKeydown);
        try {
            showLocalMenu({ options: ['First', 'Second'], x: 20, y: 30, onSelect: select });
            const down = new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true, cancelable: true });
            document.body.dispatchEvent(down);
            expect(down.defaultPrevented).toBe(true);
            expect(document.querySelector('.tty-menu-row.is-active').textContent).toContain('Second');
            document.body.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }));
            expect(select).toHaveBeenCalledWith(1);
            expect(underlyingKeydown).not.toHaveBeenCalled();
            expect(terminalMenuSelectMock).not.toHaveBeenCalled();
        } finally {
            document.removeEventListener('keydown', underlyingKeydown);
        }
    });

    it('skips session separators and preserves original option indices during keyboard selection', async () => {
        const { initTerminalPopupMenu, showLocalMenu } = await import('./popup_menu.js');
        initTerminalPopupMenu(document.body, { localOnly: true });
        const select = vi.fn();
        showLocalMenu({
            options: ['Current (#2)', '-', 'New session', '-', 'Other (#1)'],
            x: 20, y: 30, onSelect: select,
        });

        expect(document.querySelectorAll('#ttyphoon-listbox-menu .tty-menu-separator')).toHaveLength(2);
        document.body.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true }));
        expect(document.querySelector('.tty-menu-row.is-active').textContent).toContain('New session');
        document.body.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true }));
        expect(document.querySelector('.tty-menu-row.is-active').textContent).toContain('Other (#1)');
        document.body.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));
        expect(select).toHaveBeenCalledWith(4);
    });

    it('opens command palette at top center, hides items until typing, and selects via Go callback', async () => {
        const { initTerminalPopupMenu } = await import('./popup_menu.js');

        const canvas = document.createElement('canvas');
        document.body.appendChild(canvas);
        initTerminalPopupMenu(canvas);

        const paletteEvent = eventsOnMock.mock.calls.find(([eventName]) => eventName === 'commandPaletteOpen');
        expect(paletteEvent).toBeTruthy();

        const openPalette = paletteEvent[1];
        openPalette({
            title: 'Command Palette',
            options: [
                { title: 'Settings', icon: 0, separator: false },
                { title: 'Search Results', icon: 0, separator: false },
            ],
        });

        const listRoot = document.getElementById('ttyphoon-listbox-menu');
        expect(listRoot.style.display).toBe('block');

        // Search field should be visible and focused, but no rows yet.
        const searchWrap = listRoot.querySelector('.tty-listbox-search');
        const searchInput = listRoot.querySelector('.tty-listbox-search-input');
        expect(searchWrap.style.display).toBe('block');
        expect(document.activeElement).toBe(searchInput);
        expect(listRoot.querySelectorAll('.tty-menu-row').length).toBe(0);

        // Type to reveal matching rows.
        window.dispatchEvent(new KeyboardEvent('keydown', { key: 's', bubbles: true, cancelable: true }));
        await vi.waitFor(() => {
            expect(listRoot.querySelector('.tty-menu-row')).not.toBeNull();
        });
        const row = listRoot.querySelector('.tty-menu-row');
        expect(row).not.toBeNull();

        row.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }));
        expect(commandPaletteSelectMock).toHaveBeenCalledWith(0);
    });

    it('re-sources items from onQuery on each keystroke and selects by provider index', async () => {
        const { initTerminalPopupMenu, showLocalMenu } = await import('./popup_menu.js');

        const canvas = document.createElement('canvas');
        document.body.appendChild(canvas);
        initTerminalPopupMenu(canvas);

        const onQuery = vi.fn(async (query) => (query === 's'
            ? { options: ['sigma', 'sonar'], icons: [0, 0] }
            : { options: [], icons: [] }));
        const onSelect = vi.fn();

        showLocalMenu({
            title: 'Go to workspace symbol',
            options: [],
            icons: [],
            x: 10,
            y: 10,
            showSearch: true,
            hideItemsUntilQuery: true,
            onQuery,
            onSelect,
        });

        const listRoot = document.getElementById('ttyphoon-listbox-menu');
        expect(listRoot.style.display).toBe('block');
        // Nothing is requested until the user types.
        expect(onQuery).not.toHaveBeenCalled();
        expect(listRoot.querySelectorAll('.tty-menu-row').length).toBe(0);

        window.dispatchEvent(new KeyboardEvent('keydown', { key: 's', bubbles: true, cancelable: true }));
        await vi.waitFor(() => {
            expect(listRoot.querySelectorAll('.tty-menu-row').length).toBe(2);
        });
        expect(onQuery).toHaveBeenCalledWith('s');
        // Provider owns matching, so results are shown verbatim without local filtering.
        expect(filterStringsMock).not.toHaveBeenCalled();

        const rows = listRoot.querySelectorAll('.tty-menu-row');
        rows[1].dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }));
        expect(onSelect).toHaveBeenCalledWith(1);
    });

    it('keeps a menu opened synchronously from another menu selection', async () => {
        const { initTerminalPopupMenu, showLocalMenu } = await import('./popup_menu.js');

        const canvas = document.createElement('canvas');
        document.body.appendChild(canvas);
        initTerminalPopupMenu(canvas);

        showLocalMenu({
            title: 'LSP options',
            options: ['Go to workspace symbol...'],
            icons: [0],
            x: 10,
            y: 10,
            onSelect: () => {
                // Synchronous nested menu: the outer menu is dismissed after this
                // returns, which previously tore the new menu straight back down.
                showLocalMenu({
                    title: 'Go to workspace symbol',
                    options: [],
                    icons: [],
                    x: 10,
                    y: 10,
                    showSearch: true,
                    hideItemsUntilQuery: true,
                    onQuery: async () => ({ options: ['alpha'], icons: [0] }),
                    onSelect: () => { },
                });
            },
        });

        const listRoot = document.getElementById('ttyphoon-listbox-menu');
        const row = listRoot.querySelector('.tty-menu-row');
        row.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }));

        expect(listRoot.style.display).toBe('block');
        expect(listRoot.querySelector('.tty-menu-title').textContent).toBe('Go to workspace symbol');
        expect(listRoot.querySelector('.tty-listbox-search').style.display).toBe('block');

        window.dispatchEvent(new KeyboardEvent('keydown', { key: 'a', bubbles: true, cancelable: true }));
        await vi.waitFor(() => {
            expect(listRoot.querySelectorAll('.tty-menu-row').length).toBe(1);
        });
    });

    it('ignores stale hide animation completion when a new menu is opened', async () => {
        const { initTerminalPopupMenu } = await import('./popup_menu.js');

        const canvas = document.createElement('canvas');
        document.body.appendChild(canvas);
        initTerminalPopupMenu(canvas);

        const listMenuEvent = eventsOnMock.mock.calls.find(([eventName]) => eventName === 'terminalListMenu');
        expect(listMenuEvent).toBeTruthy();

        const showMenu = listMenuEvent[1];

        showMenu({ menuId: 1, title: 'Settings', options: ['Terminal.ColorTheme'] });

        const listRoot = document.getElementById('ttyphoon-listbox-menu');
        expect(listRoot).not.toBeNull();
        expect(listRoot.style.display).toBe('block');

        const row = listRoot.querySelector('.tty-menu-row');
        expect(row).not.toBeNull();
        row.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }));

        // Emulate backend callback opening a submenu before the previous hide animation ends.
        showMenu({ menuId: 2, title: 'Select a theme', options: ['solarized.itermcolors'] });
        expect(listRoot.style.display).toBe('block');

        listRoot.dispatchEvent(new Event('animationend', { bubbles: true }));

        expect(listRoot.style.display).toBe('block');
        expect(listRoot.querySelector('.tty-menu-title')?.textContent).toBe('Select a theme');
    });

    it('calls TerminalMenuHighlight when filter changes the highlighted item', async () => {
        const { initTerminalPopupMenu } = await import('./popup_menu.js');

        const canvas = document.createElement('canvas');
        document.body.appendChild(canvas);
        initTerminalPopupMenu(canvas);

        const listMenuEvent = eventsOnMock.mock.calls.find(([eventName]) => eventName === 'terminalListMenu');
        const showMenu = listMenuEvent[1];

        // Open menu with 3 items; index 0='Apple', 1='Apricot', 2='Banana'
        showMenu({ menuId: 5, title: 'Test', options: ['Apple', 'Apricot', 'Banana'] });
        terminalMenuHighlightMock.mockClear();

        // Type 'b' — only 'Banana' (index 2) should remain visible
        window.dispatchEvent(new KeyboardEvent('keydown', { key: 'b', bubbles: true, cancelable: true }));
        await vi.waitFor(() => {
            expect(terminalMenuHighlightMock).toHaveBeenCalledWith(5, 2);
        });
    });

    it('calls TerminalMenuHighlight when filter is cleared and highlight resets', async () => {
        const { initTerminalPopupMenu } = await import('./popup_menu.js');

        const canvas = document.createElement('canvas');
        document.body.appendChild(canvas);
        initTerminalPopupMenu(canvas);

        const listMenuEvent = eventsOnMock.mock.calls.find(([eventName]) => eventName === 'terminalListMenu');
        const showMenu = listMenuEvent[1];

        showMenu({ menuId: 6, title: 'Test', options: ['Alpha', 'Beta', 'Gamma'] });

        // Filter to 'Beta' then clear
        window.dispatchEvent(new KeyboardEvent('keydown', { key: 'b', bubbles: true, cancelable: true }));
        terminalMenuHighlightMock.mockClear();

        // Ctrl+U clears filter — should highlight first item (index 0 = 'Alpha')
        window.dispatchEvent(new KeyboardEvent('keydown', { key: 'u', ctrlKey: true, bubbles: true, cancelable: true }));

        expect(terminalMenuHighlightMock).toHaveBeenCalledWith(6, 0);
    });

    it('selects a menu item with right mouse button', async () => {
        const { initTerminalPopupMenu } = await import('./popup_menu.js');

        const canvas = document.createElement('canvas');
        document.body.appendChild(canvas);
        initTerminalPopupMenu(canvas);

        const listMenuEvent = eventsOnMock.mock.calls.find(([eventName]) => eventName === 'terminalListMenu');
        const showMenu = listMenuEvent[1];

        showMenu({ menuId: 7, title: 'Test', options: ['Alpha', 'Beta'] });

        const row = document.querySelector('.tty-menu-row');
        row.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, cancelable: true, button: 2 }));

        expect(terminalMenuSelectMock).toHaveBeenCalledWith(7, 0);
    });

    it('keeps keyboard highlight until the mouse moves again', async () => {
        const { initTerminalPopupMenu } = await import('./popup_menu.js');

        const canvas = document.createElement('canvas');
        document.body.appendChild(canvas);
        initTerminalPopupMenu(canvas);

        const listMenuEvent = eventsOnMock.mock.calls.find(([eventName]) => eventName === 'terminalListMenu');
        const showMenu = listMenuEvent[1];

        showMenu({ menuId: 8, title: 'Test', options: ['Alpha', 'Beta', 'Gamma'] });
        const listRoot = document.getElementById('ttyphoon-listbox-menu');
        terminalMenuHighlightMock.mockClear();

        const rows = Array.from(document.querySelectorAll('.tty-menu-row'));
        rows[2].dispatchEvent(new MouseEvent('mousemove', { bubbles: true, cancelable: true, clientX: 10, clientY: 30 }));

        expect(terminalMenuHighlightMock).toHaveBeenLastCalledWith(8, 2);

        terminalMenuHighlightMock.mockClear();
        window.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowUp', bubbles: true, cancelable: true }));

        expect(terminalMenuHighlightMock).toHaveBeenCalledWith(8, 1);
        expect(document.querySelector('.tty-menu-row.is-active')?.textContent).toContain('Beta');
        expect(listRoot?.dataset.hoverHighlight).toBe('false');

        terminalMenuHighlightMock.mockClear();
        rows[2].dispatchEvent(new MouseEvent('mousemove', { bubbles: true, cancelable: true, clientX: 10, clientY: 30 }));

        expect(terminalMenuHighlightMock).not.toHaveBeenCalled();
        expect(document.querySelector('.tty-menu-row.is-active')?.textContent).toContain('Beta');

        window.dispatchEvent(new MouseEvent('mousemove', { bubbles: true, cancelable: true, clientX: 11, clientY: 31 }));
    expect(listRoot?.dataset.hoverHighlight).toBe('true');
        const refreshedRows = Array.from(document.querySelectorAll('.tty-menu-row'));
        refreshedRows[2].dispatchEvent(new MouseEvent('mousemove', { bubbles: true, cancelable: true, clientX: 12, clientY: 32 }));

        expect(terminalMenuHighlightMock).toHaveBeenCalledWith(8, 2);
        expect(document.querySelector('.tty-menu-row.is-active')?.textContent).toContain('Gamma');
    });

    it('still hides the menu when the current hide animation completes', async () => {
        const { initTerminalPopupMenu } = await import('./popup_menu.js');

        const canvas = document.createElement('canvas');
        document.body.appendChild(canvas);
        initTerminalPopupMenu(canvas);

        const listMenuEvent = eventsOnMock.mock.calls.find(([eventName]) => eventName === 'terminalListMenu');
        expect(listMenuEvent).toBeTruthy();

        const showMenu = listMenuEvent[1];
        showMenu({ menuId: 3, title: 'Settings', options: ['Terminal.ColorTheme'] });

        const listRoot = document.getElementById('ttyphoon-listbox-menu');
        expect(listRoot.style.display).toBe('block');

        document.body.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, cancelable: true }));
        listRoot.dispatchEvent(new Event('animationend', { bubbles: true }));

        expect(listRoot.style.display).toBe('none');
    });

    it('collapses adjacent separators after filtering', async () => {
        const { buildFilteredItems } = await import('./popup_menu.js');

        const items = [
            { title: 'Keep One', separator: false, index: 0 },
            { title: '-', separator: true, index: 1 },
            { title: 'Drop One', separator: false, index: 2 },
            { title: '-', separator: true, index: 3 },
            { title: 'Drop Two', separator: false, index: 4 },
            { title: '-', separator: true, index: 5 },
            { title: 'Keep Two', separator: false, index: 6 },
        ];

        // Keep only edge items visible so all middle separators become adjacent.
        const filtered = buildFilteredItems(items, 'keep');
        const separatorCount = filtered.filter((item) => item.separator).length;

        expect(separatorCount).toBeLessThanOrEqual(1);
    });
});
