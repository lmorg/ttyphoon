import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import mermaid from 'mermaid';

const { getCustomRegexpMock, getImageMock, hyperlinkOpenWithDefaultMock, openURLInNewWindowMock,
    copyImageMock, copyTextMock, showLocalMenuMock } = vi.hoisted(() => ({
    getCustomRegexpMock: vi.fn(() => Promise.resolve([])),
    getImageMock: vi.fn(() => Promise.resolve('')),
    hyperlinkOpenWithDefaultMock: vi.fn(() => Promise.resolve()),
    openURLInNewWindowMock: vi.fn(() => Promise.resolve()),
    copyImageMock: vi.fn(() => Promise.resolve()),
    copyTextMock: vi.fn(() => Promise.resolve()),
    showLocalMenuMock: vi.fn(),
}));

vi.mock('./wails-bindings.js', () => ({
    GetImage: getImageMock,
    GetCustomRegexp: getCustomRegexpMock,
    HyperlinkOpenWithDefault: hyperlinkOpenWithDefaultMock,
    OpenURLInNewWindow: openURLInNewWindowMock,
    TerminalCopyImageDataURL: copyImageMock,
}));

vi.mock('./wails-runtime.js', () => ({ ClipboardSetText: copyTextMock, EventsOn: vi.fn() }));
vi.mock('./popup_menu', () => ({ showLocalMenu: showLocalMenuMock }));

vi.mock('mermaid', () => ({
    default: {
        initialize: vi.fn(),
        render: vi.fn(() => Promise.resolve({
            svg: '<svg viewBox="0 0 40 20"><text>Diagram</text></svg>',
        })),
    },
}));

import {
    applyMarkdownImageAltSizing, autoHyperlink, enableFullscreenMermaidDiagrams, notesAssetURL,
    parseMarkdownImageAltSizing, processLinks, processMarkdownContainer, processWailsImages, renderMermaidDiagrams, setMermaidCopyErrorHandler,
} from './markdown-utils.js';
import { initMarkdownModal, showMarkdownModal } from './markdown-modal.js';

describe('Mermaid diagram context menu', () => {
    const source = 'flowchart TD\n  A["Hello"] --> B["World"]\n';
    const png = 'data:image/png;base64,UE5H';
    let notify;
    let parentMenu;

    beforeEach(() => {
        document.body.replaceChildren();
        document.body.className = '';
        showLocalMenuMock.mockReset();
        copyImageMock.mockReset().mockResolvedValue();
        copyTextMock.mockReset().mockResolvedValue();
        notify = vi.fn();
        setMermaidCopyErrorHandler(notify);
        parentMenu = vi.fn();

        vi.stubGlobal('Image', class {
            naturalWidth = 40;
            naturalHeight = 20;
            set src(value) {
                this.source = value;
                queueMicrotask(() => this.onload?.());
            }
        });
        vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue({ drawImage: vi.fn() });
        vi.spyOn(HTMLCanvasElement.prototype, 'toDataURL').mockReturnValue(png);
    });

    afterEach(() => {
        document.getElementById('fullscreen-image-overlay')?.click();
        document.body.replaceChildren();
        setMermaidCopyErrorHandler(null);
        vi.restoreAllMocks();
        vi.unstubAllGlobals();
    });

    async function renderDiagram(container) {
        const pre = document.createElement('pre');
        const code = document.createElement('code');
        code.className = 'language-mermaid';
        code.textContent = source;
        pre.append(code);
        container.append(pre);
        document.body.append(container);
        container.addEventListener('contextmenu', parentMenu);
        await renderMermaidDiagrams(container);
        enableFullscreenMermaidDiagrams(container);
        enableFullscreenMermaidDiagrams(container);
        return container.querySelector('.mermaid-diagram');
    }

    it('keeps remote Mermaid source as code without rendering resource-bearing SVG', async () => {
        mermaid.render.mockClear();
        const container = document.createElement('div');
        const code = document.createElement('code');
        code.className = 'language-mermaid';
        code.textContent = source;
        const pre = document.createElement('pre');
        pre.append(code);
        container.append(pre);
        await processMarkdownContainer(container, { mermaid: false });
        expect(mermaid.render).not.toHaveBeenCalled();
        expect(container.querySelector('pre code').textContent).toBe(source);
        expect(container.querySelector('svg')).toBeNull();
    });

    it.each([
        ['Notes Markdown', 'notes-preview', false],
        ['AI output', 'notes-ai-job', false],
        ['Notes fullscreen', 'notes-preview', true],
        ['AI fullscreen', 'notes-ai-job', true],
    ])('copies rendered PNG and source from %s', async (_label, className, fullscreen) => {
        const container = document.createElement('div');
        container.className = className;
        const diagram = await renderDiagram(container);
        let svg = diagram.querySelector('svg');
        if (fullscreen) {
            svg.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }));
            svg = document.querySelector('#fullscreen-image-overlay svg');
            expect(svg).not.toBeNull();
        }
        const event = new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 24, clientY: 36 });
        svg.querySelector('text').dispatchEvent(event);

        expect(event.defaultPrevented).toBe(true);
        expect(parentMenu).not.toHaveBeenCalled();
        expect(showLocalMenuMock).toHaveBeenCalledOnce();
        const menu = showLocalMenuMock.mock.calls[0][0];
        expect(menu.options).toEqual(['Copy diagram as PNG', 'Copy Mermaid code']);
        expect(menu).toMatchObject({ x: 24, y: 36, showNextToMouseCursor: true });
        await menu.onSelect(0);
        expect(copyImageMock).toHaveBeenCalledWith(png);
        expect(copyTextMock).not.toHaveBeenCalled();
        await menu.onSelect(1);
        expect(copyTextMock).toHaveBeenCalledWith(source);
        expect(notify).not.toHaveBeenCalled();
    });

    it('overrides menus on elements inside a diagram even with a selection', async () => {
        const diagram = await renderDiagram(document.createElement('div'));
        const text = diagram.querySelector('text');
        const childMenu = vi.fn();
        text.addEventListener('contextmenu', childMenu);
        const range = document.createRange();
        range.selectNodeContents(text);
        window.getSelection().removeAllRanges();
        window.getSelection().addRange(range);
        text.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true }));
        expect(childMenu).not.toHaveBeenCalled();
        expect(parentMenu).not.toHaveBeenCalled();
        expect(showLocalMenuMock.mock.calls[0][0].options).toEqual(['Copy diagram as PNG', 'Copy Mermaid code']);
        window.getSelection().removeAllRanges();
    });

    it.each([0, 1])('reports failures from copy action %i', async (index) => {
        const diagram = await renderDiagram(document.createElement('div'));
        diagram.querySelector('svg').dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true }));
        const error = new Error('Clipboard unavailable');
        if (index === 0) copyImageMock.mockRejectedValueOnce(error);
        else copyTextMock.mockRejectedValueOnce(error);
        const log = vi.spyOn(console, 'error').mockImplementation(() => {});
        await showLocalMenuMock.mock.calls[0][0].onSelect(index);
        expect(notify).toHaveBeenCalledWith(expect.stringContaining('Clipboard unavailable'), 'error');
        expect(log).toHaveBeenCalledOnce();
    });

    it('supports the diagram menu in the Markdown modal and its fullscreen view', async () => {
        initMarkdownModal({ onPrint: vi.fn() });
        await showMarkdownModal(`\`\`\`mermaid\n${source}\`\`\``);
        const diagram = document.querySelector('#markdown-modal-body .mermaid-diagram');
        diagram.querySelector('svg').dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }));
        const svg = document.querySelector('#fullscreen-image-overlay svg');
        expect(svg).not.toBeNull();
        svg.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true }));
        expect(showLocalMenuMock).toHaveBeenCalledOnce();
        expect(showLocalMenuMock.mock.calls[0][0].options).toEqual(['Copy diagram as PNG', 'Copy Mermaid code']);
        await showLocalMenuMock.mock.calls[0][0].onSelect(1);
        expect(copyTextMock).toHaveBeenCalledWith(source);
    });
});

describe('wails image asset rewriting', () => {
    const containerWith = (src) => {
        const container = document.createElement('div');
        container.innerHTML = `<img src="${src}">`;
        return container;
    };

    it('rewrites wails image urls onto the asset endpoint without touching the bridge', () => {
        const container = containerWith('wails://wails/images/diagram.png');

        processWailsImages(container);

        const img = container.querySelector('img');
        expect(img.getAttribute('src')).toBe('/__asset?path=images%2Fdiagram.png');
        expect(img.dataset.originalFilename).toBe('diagram.png');
        expect(getImageMock).not.toHaveBeenCalled();
    });

    it.each([
        'wails://localhost/images/diagram.png',
        'wails://localhost:34115/images/diagram.png',
        'http://wails.localhost/images/diagram.png',
        'http://wails.localhost:34115/images/diagram.png',
    ])('rewrites v3 image origin %s', (source) => {
        const container = containerWith(source);

        processWailsImages(container);

        expect(container.querySelector('img').getAttribute('src'))
            .toBe('/__asset?path=images%2Fdiagram.png');
    });

    it('decodes percent escapes so the handler receives the real filename', () => {
        const container = containerWith('wails://wails/my%20diagram.png');

        processWailsImages(container);

        expect(container.querySelector('img').getAttribute('src'))
            .toBe('/__asset?path=my%20diagram.png');
        expect(container.querySelector('img').dataset.originalFilename).toBe('my diagram.png');
    });

    it('preserves an absolute local image path when the webview resolves it against its Wails origin', () => {
        const absolutePath = '/Users/laurencemorgan/Documents/ttyphoon/.images/generated-image-20260929-160156.png';
        const container = containerWith(absolutePath);
        const img = container.querySelector('img');
        let resolvedSrc = `wails://wails${absolutePath}`;
        Object.defineProperty(img, 'src', {
            configurable: true,
            get: () => resolvedSrc,
            set: (value) => {
                img.setAttribute('src', value);
                resolvedSrc = `wails://wails${value}`;
            },
        });

        processWailsImages(container);

        expect(img.getAttribute('src')).toBe(notesAssetURL(absolutePath));
        expect(img.dataset.originalFilename).toBe('generated-image-20260929-160156.png');
    });

    it('is idempotent so repeated passes do not double-encode the path', () => {
        const container = containerWith('wails://wails.localhost:34115/images/diagram.png');

        processWailsImages(container);
        const first = container.querySelector('img').getAttribute('src');
        processWailsImages(container);

        expect(container.querySelector('img').getAttribute('src')).toBe(first);
    });

    it('leaves non-wails sources alone', () => {
        const container = containerWith('https://example.com/diagram.png');

        processWailsImages(container);

        expect(container.querySelector('img').getAttribute('src')).toBe('https://example.com/diagram.png');
    });

    it('encodes paths that would otherwise break the query string', () => {
        expect(notesAssetURL('a b/c&d.png')).toBe('/__asset?path=a%20b%2Fc%26d.png');
    });

    it('routes detached-window assets through that window context', () => {
        const previous = window.ttyphoonNotesWindow;
        window.ttyphoonNotesWindow = { id: 'notes-window-1' };
        try {
            expect(notesAssetURL('images/diagram.png'))
                .toBe('/__asset?path=images%2Fdiagram.png&window=notes-window-1');
        } finally {
            if (previous === undefined) {
                delete window.ttyphoonNotesWindow;
            } else {
                window.ttyphoonNotesWindow = previous;
            }
        }
    });
});

describe('markdown image alt sizing', () => {
    it('keeps alt text unchanged when no colon is present', () => {
        const parsed = parseMarkdownImageAltSizing('example');
        expect(parsed.altText).toBe('example');
        expect(parsed.sizing).toBeNull();
    });

    it('parses percentage sizing after a colon and preserves pre-colon alt text', () => {
        const parsed = parseMarkdownImageAltSizing('example:20%');
        expect(parsed.altText).toBe('example');
        expect(parsed.sizing).toEqual({ unit: '%', value: 20 });
    });

    it('parses pixel sizing after a colon and preserves pre-colon alt text', () => {
        const parsed = parseMarkdownImageAltSizing('example:20px');
        expect(parsed.altText).toBe('example');
        expect(parsed.sizing).toEqual({ unit: 'px', value: 20 });
    });

    it('treats unknown suffixes as no sizing while preserving pre-colon alt text', () => {
        const parsed = parseMarkdownImageAltSizing('example:unknown');
        expect(parsed.altText).toBe('example:unknown');
        expect(parsed.sizing).toBeNull();
    });

    it('supports empty alt text with sizing token', () => {
        const parsed = parseMarkdownImageAltSizing(':20%');
        expect(parsed.altText).toBe('');
        expect(parsed.sizing).toEqual({ unit: '%', value: 20 });
    });

    it('applies sizing styles and preserves aspect-ratio behavior', () => {
        const container = document.createElement('div');
        container.innerHTML = [
            '<img id="img-original" alt="example" src="example.jpg">',
            '<img id="img-percent" alt="example:20%" src="example.jpg">',
            '<img id="img-px" alt="example:20px" src="example.jpg">',
            '<img id="img-empty-alt" alt=":30%" src="example.jpg">',
            '<img id="img-invalid" alt="example:abc" src="example.jpg">',
        ].join('');

        applyMarkdownImageAltSizing(container);

        const original = container.querySelector('#img-original');
        expect(original.alt).toBe('example');
        expect(original.style.maxWidth).toBe('100%');
        expect(original.style.maxHeight).toBe('none');
        expect(original.style.width).toBe('auto');
        expect(original.style.height).toBe('auto');

        const percent = container.querySelector('#img-percent');
        expect(percent.alt).toBe('example');
        expect(percent.style.maxWidth).toBe('min(100%, 20vw)');
        expect(percent.style.maxHeight).toBe('20vh');
        expect(percent.style.width).toBe('auto');
        expect(percent.style.height).toBe('auto');

        const px = container.querySelector('#img-px');
        expect(px.alt).toBe('example');
        expect(px.style.maxWidth).toBe('min(100%, 20px)');
        expect(px.style.maxHeight).toBe('20px');
        expect(px.style.width).toBe('auto');
        expect(px.style.height).toBe('auto');

        const emptyAlt = container.querySelector('#img-empty-alt');
        expect(emptyAlt.alt).toBe('');
        expect(emptyAlt.style.maxWidth).toBe('min(100%, 30vw)');
        expect(emptyAlt.style.maxHeight).toBe('30vh');

        const invalid = container.querySelector('#img-invalid');
        expect(invalid.alt).toBe('example:abc');
        expect(invalid.style.maxWidth).toBe('100%');
        expect(invalid.style.maxHeight).toBe('none');
    });
});

describe('custom markdown hyperlinks', () => {
    it('dispatches user-question write-in mode from the link URL', () => {
        const container = document.createElement('div');
        container.innerHTML = '<a href="ttyphoon://ai-user-question?request=uq-1&amp;mode=text">Write an answer...</a>';
        processLinks(container);
        const link = container.querySelector('a');
        const handler = vi.fn();
        link.addEventListener('ttyphoon-ai-user-question', handler);

        link.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }));

        expect(handler).toHaveBeenCalledOnce();
        expect(handler.mock.calls[0][0].detail).toMatchObject({
            requestId: 'uq-1',
            answer: '',
            mode: 'text',
        });
    });

    it('opens HTTP(S) links in a new Wails window on Command-click', () => {
        openURLInNewWindowMock.mockClear();
        hyperlinkOpenWithDefaultMock.mockClear();
        const container = document.createElement('div');
        container.innerHTML = '<a href="https://example.com/page">Example</a>';
        processLinks(container);

        const link = container.querySelector('a');
        link?.dispatchEvent(new MouseEvent('click', {
            metaKey: true,
            bubbles: true,
            cancelable: true,
        }));

        expect(openURLInNewWindowMock).toHaveBeenCalledWith('https://example.com/page');
        expect(hyperlinkOpenWithDefaultMock).not.toHaveBeenCalled();
    });

    it('opens HTTP(S) links in a new Wails window on middle-click', () => {
        openURLInNewWindowMock.mockClear();
        const container = document.createElement('div');
        container.innerHTML = '<a href="https://example.com/page">Example</a>';
        processLinks(container);

        const link = container.querySelector('a');
        link?.dispatchEvent(new MouseEvent('auxclick', { button: 1, bubbles: true, cancelable: true }));

        expect(openURLInNewWindowMock).toHaveBeenCalledWith('https://example.com/page');
        expect(hyperlinkOpenWithDefaultMock).not.toHaveBeenCalled();
    });

    it('keeps non-web middle-click links on the default handler', () => {
        hyperlinkOpenWithDefaultMock.mockClear();
        openURLInNewWindowMock.mockClear();
        const container = document.createElement('div');
        container.innerHTML = '<a href="mailto:user@example.com">Email</a>';
        processLinks(container);

        const link = container.querySelector('a');
        link?.dispatchEvent(new MouseEvent('auxclick', { button: 1, bubbles: true, cancelable: true }));

        expect(openURLInNewWindowMock).not.toHaveBeenCalled();
        expect(hyperlinkOpenWithDefaultMock).toHaveBeenCalledWith('mailto:user@example.com');
    });

    it('rewrites matching text to a ttyphoon URL', async () => {
        getCustomRegexpMock.mockResolvedValueOnce([{
            pattern: '(HAP-[0-9]+)',
            link: 'ttyphoon://ai?prompt=$1&tools=jira',
        }]);
        const container = document.createElement('div');
        container.textContent = 'Review HAP-13379 now';

        await autoHyperlink(container);

        const link = container.querySelector('a');
        expect(link).not.toBeNull();
        expect(link?.textContent).toBe('HAP-13379');
        expect(link?.getAttribute('href')).toBe('ttyphoon://ai?prompt=HAP-13379&tools=jira');
    });

    it('retries when the initial custom-regex lookup is empty', async () => {
        const callsBefore = getCustomRegexpMock.mock.calls.length;
        getCustomRegexpMock
            .mockResolvedValueOnce([])
            .mockResolvedValueOnce([{
                pattern: '(HAP-[0-9]+)',
                link: 'ttyphoon://ai?prompt=$1',
            }]);

        const first = document.createElement('div');
        first.textContent = 'HAP-1';
        await autoHyperlink(first);
        expect(first.querySelector('a')).toBeNull();

        const second = document.createElement('div');
        second.textContent = 'HAP-2';
        await autoHyperlink(second);
        expect(second.querySelector('a')?.getAttribute('href')).toBe('ttyphoon://ai?prompt=HAP-2');
        expect(getCustomRegexpMock).toHaveBeenCalledTimes(callsBefore + 2);
    });

    it('opens an auto-hyperlinked external URL once across repeated markdown passes', async () => {
        hyperlinkOpenWithDefaultMock.mockClear();
        getCustomRegexpMock.mockResolvedValueOnce([{
            pattern: '(HAP-[0-9]+)',
            link: 'https://jira.example/browse/$1',
        }]);
        const container = document.createElement('div');
        container.textContent = 'Review HAP-13379 now';

        await autoHyperlink(container);
        processLinks(container);
        processLinks(container);

        const link = container.querySelector('a');
        link?.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }));
        expect(hyperlinkOpenWithDefaultMock).toHaveBeenCalledTimes(1);
        link?.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }));
        expect(hyperlinkOpenWithDefaultMock).toHaveBeenCalledTimes(2);
    });
});
