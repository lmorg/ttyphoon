import { beforeEach, describe, expect, it, vi } from 'vitest';
import {
    attachMonacoEditorHooks,
    attachMonacoFontMetricsRefresh,
    attachMonacoDefinitionCursor,
    attachMonacoSpellcheckContextMenu,
    registerMonacoDefinitionOpener,
} from './monaco_adapter';
import { showSpellcheckSuggestionsPopup } from './spellcheck';

vi.mock('./spellcheck', () => ({ showSpellcheckSuggestionsPopup: vi.fn() }));
vi.mock('./vim-mode', () => ({ MODE_LABELS: {} }));

describe('Monaco Escape priority', () => {
    let node;
    let editor;
    let hover;
    let options;
    let toggleVim;
    let nativeKeydown;
    let handle;

    beforeEach(() => {
        document.body.innerHTML = '<div id="editor"><textarea></textarea><div class="suggest-widget visible"></div></div>';
        node = document.getElementById('editor');
        hover = { isHoverVisible: true, hideContentHover: vi.fn(() => { hover.isHoverVisible = false; }) };
        editor = {
            getContainerDomNode: () => node,
            getContribution: () => hover,
            onKeyDown: () => ({ dispose: vi.fn() }),
            onDidType: () => ({ dispose: vi.fn() }),
            trigger: vi.fn(() => node.querySelector('.suggest-widget').classList.remove('visible')),
        };
        options = { onEscape: vi.fn(() => false) };
        toggleVim = vi.fn(() => true);
        nativeKeydown = vi.fn();
        node.querySelector('textarea').addEventListener('keydown', nativeKeydown);
        handle = attachMonacoEditorHooks(editor, options, toggleVim);
    });

    const escape = () => {
        const event = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true });
        document.querySelector('#editor textarea').dispatchEvent(event);
        return event;
    };

    it('dismisses hover, then suggestions, then toggles Vim on separate keypresses', () => {
        expect(escape().defaultPrevented).toBe(true);
        expect(hover.hideContentHover).toHaveBeenCalledOnce();
        expect(editor.trigger).not.toHaveBeenCalled();
        expect(toggleVim).not.toHaveBeenCalled();
        expect(escape().defaultPrevented).toBe(true);
        expect(editor.trigger).toHaveBeenCalledWith('keyboard', 'hideSuggestWidget', null);
        expect(toggleVim).not.toHaveBeenCalled();
        expect(escape().defaultPrevented).toBe(true);
        expect(toggleVim).toHaveBeenCalledOnce();
        expect(nativeKeydown).not.toHaveBeenCalled();
        handle.dispose();
    });

    it('dismisses external Notes tooltips before suggestions without reaching Vim', () => {
        hover.isHoverVisible = false;
        options.onEscape.mockReturnValueOnce(true);
        escape();
        expect(options.onEscape).toHaveBeenCalledOnce();
        expect(editor.trigger).not.toHaveBeenCalled();
        expect(toggleVim).not.toHaveBeenCalled();
        expect(nativeKeydown).not.toHaveBeenCalled();
        escape();
        expect(editor.trigger).toHaveBeenCalledWith('keyboard', 'hideSuggestWidget', null);
        handle.dispose();
    });

    it('dismisses parameter hints before suggestions', () => {
        hover.isHoverVisible = false;
        node.insertAdjacentHTML('beforeend', '<div class="parameter-hints-widget visible"></div>');
        escape();
        expect(editor.trigger).toHaveBeenCalledWith('keyboard', 'closeParameterHints', null);
        expect(toggleVim).not.toHaveBeenCalled();
        expect(nativeKeydown).not.toHaveBeenCalled();
        handle.dispose();
    });

    it('allows unhandled editor keys through and removes its capture handler on disposal', () => {
        hover.isHoverVisible = false;
        node.querySelector('.suggest-widget').remove();
        toggleVim.mockReturnValue(false);
        expect(escape().defaultPrevented).toBe(false);
        expect(nativeKeydown).toHaveBeenCalledOnce();
        handle.dispose();
        toggleVim.mockClear();
        escape();
        expect(toggleVim).not.toHaveBeenCalled();
        expect(nativeKeydown).toHaveBeenCalledTimes(2);
    });
});

describe('Monaco webfont metrics', () => {
    let fonts;
    let finishLoading;
    let monaco;
    let editor;

    beforeEach(() => {
        fonts = new EventTarget();
        fonts.ready = new Promise((resolve) => { finishLoading = resolve; });
        monaco = { editor: { remeasureFonts: vi.fn() } };
        editor = { layout: vi.fn() };
    });

    it('invalidates cached fallback widths before laying out once fonts are ready', async () => {
        const handle = attachMonacoFontMetricsRefresh(monaco, editor, fonts);
        expect(monaco.editor.remeasureFonts).not.toHaveBeenCalled();
        finishLoading();
        await fonts.ready;
        expect(monaco.editor.remeasureFonts).toHaveBeenCalledOnce();
        expect(editor.layout).toHaveBeenCalledOnce();
        expect(monaco.editor.remeasureFonts.mock.invocationCallOrder[0])
            .toBeLessThan(editor.layout.mock.invocationCallOrder[0]);
        handle.dispose();
    });

    it('remeasures later font loads and stops listening on disposal', () => {
        const handle = attachMonacoFontMetricsRefresh(monaco, editor, fonts);
        fonts.dispatchEvent(new Event('loadingdone'));
        fonts.dispatchEvent(new Event('loadingdone'));
        expect(monaco.editor.remeasureFonts).toHaveBeenCalledTimes(2);
        expect(editor.layout).toHaveBeenCalledTimes(2);
        handle.dispose();
        fonts.dispatchEvent(new Event('loadingdone'));
        expect(editor.layout).toHaveBeenCalledTimes(2);
    });

    it('does not refresh an editor disposed before initial font loading finishes', async () => {
        const handle = attachMonacoFontMetricsRefresh(monaco, editor, fonts);
        handle.dispose();
        finishLoading();
        await fonts.ready;
        expect(monaco.editor.remeasureFonts).not.toHaveBeenCalled();
        expect(editor.layout).not.toHaveBeenCalled();
    });
});

describe('Monaco spelling context menu', () => {
    let node;
    let editor;
    let findMisspelling;
    let replaceMisspelling;
    let normalMenu;
    let handle;
    const typo = { wordStart: 0, wordLength: 7, misspeltWord: 'mispelt', suggestions: ['misspelt'] };

    beforeEach(() => {
        vi.clearAllMocks();
        document.body.innerHTML = '<div id="editor"></div>';
        node = document.getElementById('editor');
        editor = {
            getContainerDomNode: () => node,
            getTargetAtClientPoint: vi.fn(() => ({ position: { lineNumber: 1, column: 3 } })),
            getModel: () => ({ getOffsetAt: () => 2 }),
        };
        findMisspelling = vi.fn(() => typo);
        replaceMisspelling = vi.fn();
        normalMenu = vi.fn();
        node.addEventListener('contextmenu', normalMenu);
        handle = attachMonacoSpellcheckContextMenu(editor, findMisspelling, replaceMisspelling);
    });

    it('leaves left-click caret placement and selection alone', () => {
        for (const type of ['mousedown', 'click']) {
            const event = new MouseEvent(type, { button: 0, bubbles: true, cancelable: true });
            node.dispatchEvent(event);
            expect(event.defaultPrevented).toBe(false);
        }
        expect(showSpellcheckSuggestionsPopup).not.toHaveBeenCalled();
        expect(findMisspelling).not.toHaveBeenCalled();
    });

    it('opens suggestions on right-click instead of the general editor menu', () => {
        const event = new MouseEvent('contextmenu', { button: 2, clientX: 40, clientY: 60, bubbles: true, cancelable: true });
        node.dispatchEvent(event);
        expect(editor.getTargetAtClientPoint).toHaveBeenCalledWith(40, 60);
        expect(findMisspelling).toHaveBeenCalledWith(2);
        expect(event.defaultPrevented).toBe(true);
        expect(normalMenu).not.toHaveBeenCalled();
        expect(showSpellcheckSuggestionsPopup).toHaveBeenCalledWith(40, 60, typo, expect.any(Function));
        showSpellcheckSuggestionsPopup.mock.calls[0][3]('misspelt');
        expect(replaceMisspelling).toHaveBeenCalledWith(typo, 'misspelt');
    });

    it('passes right-clicks outside misspellings through to the normal menu', () => {
        findMisspelling.mockReturnValue(null);
        const event = new MouseEvent('contextmenu', { button: 2, bubbles: true, cancelable: true });
        node.dispatchEvent(event);
        expect(event.defaultPrevented).toBe(false);
        expect(normalMenu).toHaveBeenCalledOnce();
        expect(showSpellcheckSuggestionsPopup).not.toHaveBeenCalled();
    });

    it('ignores editor margins and removes its listener on disposal', () => {
        editor.getTargetAtClientPoint.mockReturnValue(null);
        node.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true }));
        expect(findMisspelling).not.toHaveBeenCalled();
        handle.dispose();
        editor.getTargetAtClientPoint.mockClear();
        node.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true }));
        expect(editor.getTargetAtClientPoint).not.toHaveBeenCalled();
        expect(normalMenu).toHaveBeenCalledTimes(2);
    });
});

describe('Monaco definition opener', () => {
    it('routes cross-file definitions from its own editor through the Notes callback', async () => {
        const editor = { getModel: vi.fn(() => ({ uri: 'file:///project/source.go' })) };
        const model = editor.getModel();
        const resource = { toString: () => 'file:///project/definition.go' };
        const position = { lineNumber: 8, column: 3 };
        const openDefinition = vi.fn(async () => true);
        let opener;
        const registration = { dispose: vi.fn() };
        const monaco = {
            editor: {
                registerEditorOpener: vi.fn((value) => {
                    opener = value;
                    return registration;
                }),
            },
        };

        expect(registerMonacoDefinitionOpener(monaco, editor, openDefinition)).toBe(registration);
        expect(await opener.openCodeEditor({}, resource, position)).toBe(false);
        expect(openDefinition).not.toHaveBeenCalled();

        expect(await opener.openCodeEditor(editor, resource, position)).toBe(true);
        expect(openDefinition).toHaveBeenCalledWith({
            model,
            uri: 'file:///project/definition.go',
            position,
        });
    });
});

describe('Monaco definition cursor', () => {
    it.each([
        ['MacIntel', 'Meta', 'metaKey'],
        ['Linux x86_64', 'Control', 'ctrlKey'],
    ])('underlines the hovered word on %s while %s is held', (platform, key, modifier) => {
        vi.stubGlobal('navigator', { platform });
        const container = document.createElement('div');
        const model = { getWordAtPosition: vi.fn(() => ({ word: 'symbol', startColumn: 2, endColumn: 8 })) };
        const decorations = { set: vi.fn(), clear: vi.fn() };
        const disposables = { mouse: vi.fn(), model: vi.fn(), content: vi.fn() };
        let onMouseMove;
        let onModelChange;
        let onContentChange;
        const editor = {
            getContainerDomNode: () => container,
            getModel: () => model,
            createDecorationsCollection: () => decorations,
            onMouseMove: (callback) => {
                onMouseMove = callback;
                return { dispose: disposables.mouse };
            },
            onDidChangeModel: (callback) => {
                onModelChange = callback;
                return { dispose: disposables.model };
            },
            onDidChangeModelContent: (callback) => {
                onContentChange = callback;
                return { dispose: disposables.content };
            },
        };
        const position = { lineNumber: 1, column: 3 };
        const handle = attachMonacoDefinitionCursor(editor);

        onMouseMove({
            event: { browserEvent: { [modifier]: false } },
            target: { position },
        });
        expect(container.classList.contains('notes-monaco-definition-modifier-held')).toBe(false);
        expect(decorations.set).not.toHaveBeenCalled();

        window.dispatchEvent(new KeyboardEvent('keydown', {
            key,
            [modifier]: true,
        }));
        expect(container.classList.contains('notes-monaco-definition-modifier-held')).toBe(true);
        expect(decorations.set).toHaveBeenLastCalledWith([{
            range: { startLineNumber: 1, startColumn: 2, endLineNumber: 1, endColumn: 8 },
            options: { inlineClassName: 'notes-monaco-definition-underline' },
        }]);

        model.getWordAtPosition.mockReturnValue({ word: 'other', startColumn: 4, endColumn: 9 });
        onMouseMove({
            event: { browserEvent: { [modifier]: true } },
            target: { position: { lineNumber: 2, column: 5 } },
        });
        expect(decorations.set).toHaveBeenLastCalledWith([{
            range: { startLineNumber: 2, startColumn: 4, endLineNumber: 2, endColumn: 9 },
            options: { inlineClassName: 'notes-monaco-definition-underline' },
        }]);

        model.getWordAtPosition.mockReturnValue(null);
        onMouseMove({ event: { browserEvent: { [modifier]: true } }, target: { position } });
        expect(decorations.set).toHaveBeenLastCalledWith([]);
        model.getWordAtPosition.mockReturnValue({ word: 'symbol', startColumn: 2, endColumn: 8 });
        onMouseMove({ event: { browserEvent: { [modifier]: true } }, target: { position } });
        window.dispatchEvent(new KeyboardEvent('keyup', {
            key,
            [modifier]: false,
        }));
        expect(container.classList.contains('notes-monaco-definition-modifier-held')).toBe(false);
        expect(decorations.set).toHaveBeenLastCalledWith([]);

        onMouseMove({ event: { browserEvent: { [modifier]: true } }, target: { position } });
        container.dispatchEvent(new MouseEvent('mouseleave'));
        expect(decorations.set).toHaveBeenLastCalledWith([]);
        onMouseMove({ event: { browserEvent: { [modifier]: true } }, target: { position } });
        onModelChange();
        expect(decorations.set).toHaveBeenLastCalledWith([]);
        onMouseMove({ event: { browserEvent: { [modifier]: true } }, target: { position } });
        onContentChange();
        expect(decorations.set).toHaveBeenLastCalledWith([]);
        onMouseMove({ event: { browserEvent: { [modifier]: true } }, target: { position } });
        window.dispatchEvent(new Event('blur'));
        expect(decorations.set).toHaveBeenLastCalledWith([]);
        onMouseMove({ event: { browserEvent: { [modifier]: true } }, target: { position } });
        handle.dispose();
        expect(decorations.clear).toHaveBeenCalledOnce();
        expect(container.classList.contains('notes-monaco-definition-modifier-held')).toBe(false);
        expect(disposables.mouse).toHaveBeenCalledOnce();
        expect(disposables.model).toHaveBeenCalledOnce();
        expect(disposables.content).toHaveBeenCalledOnce();
        vi.unstubAllGlobals();
    });
});

describe('Monaco DOM hooks after a model switch', () => {
    it('keep handling events once setModel() replaces the editor view node', () => {
        document.body.innerHTML = '<div id="container"><div class="monaco-editor"></div></div>';
        const container = document.getElementById('container');
        let view = container.firstElementChild;
        const editor = {
            getContainerDomNode: () => container,
            getDomNode: () => view,
            getContribution: () => null,
            onKeyDown: () => ({ dispose: vi.fn() }),
            onDidType: () => ({ dispose: vi.fn() }),
            getTargetAtClientPoint: () => ({ position: { lineNumber: 1, column: 1 } }),
            getModel: () => ({ getOffsetAt: () => 0 }),
            // Monaco builds a new view, and so a new getDomNode(), per model.
            setModel() {
                view = document.createElement('div');
                view.className = 'monaco-editor';
                container.replaceChildren(view);
            },
        };
        const onContextMenu = vi.fn();
        const toggleVim = vi.fn(() => true);
        const findMisspelling = vi.fn(() => null);
        const hooks = attachMonacoEditorHooks(editor, { onContextMenu }, toggleVim);
        const spelling = attachMonacoSpellcheckContextMenu(editor, findMisspelling, vi.fn());

        editor.setModel();
        view.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true }));
        view.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }));

        expect(findMisspelling).toHaveBeenCalledOnce();
        expect(onContextMenu).toHaveBeenCalledOnce();
        expect(toggleVim).toHaveBeenCalledOnce();
        hooks.dispose();
        spelling.dispose();
    });
});
