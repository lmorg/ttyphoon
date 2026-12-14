/**
 * Shared utilities for markdown rendering across notes.js and markdown.js
 */

import { GetCustomRegexp, HyperlinkOpenWithDefault, OpenURLInNewWindow, TerminalCopyImageDataURL } from './wails-bindings.js';
import { ClipboardSetText } from './wails-runtime.js';
import { showLocalMenu } from './popup_menu';
import { imageToPNG, snapshotSVG } from './copy-formatted';
import { showFullscreenImageOverlay } from './fullscreen-image-overlay';
import { marked } from "marked";
import { gfmHeadingId } from "marked-gfm-heading-id";
import mermaid from "mermaid";
import hljs from "highlight.js/lib/common";

const hljsLanguageLoaders = import.meta.glob('../node_modules/highlight.js/lib/languages/*.js');
const mermaidSources = new WeakMap();
let mermaidCopyErrorHandler = null;

export function setMermaidCopyErrorHandler(handler) {
    mermaidCopyErrorHandler = handler;
}

function showMermaidContextMenu(event, svg, source) {
    event.preventDefault();
    event.stopPropagation();

    let svgSnapshot;
    let snapshotError;
    try {
        if (!svg) throw new Error('The rendered diagram has no SVG');
        svgSnapshot = snapshotSVG(svg);
    } catch (error) {
        snapshotError = error;
    }

    showLocalMenu({
        title: 'Mermaid diagram',
        options: ['Copy diagram as PNG', 'Copy Mermaid code'],
        icons: [0xf0c5, 0xf0c5],
        x: event.clientX,
        y: event.clientY,
        showNextToMouseCursor: true,
        onSelect: async (index) => {
            if (index !== 0 && index !== 1) return;
            try {
                if (index === 0) {
                    if (snapshotError) throw snapshotError;
                    const png = await imageToPNG({ svg: svgSnapshot });
                    if (!png.startsWith('data:image/png;base64,')) {
                        throw new Error('Image conversion returned no PNG');
                    }
                    await TerminalCopyImageDataURL(png);
                } else {
                    await ClipboardSetText(source);
                }
            } catch (error) {
                const action = index === 0 ? 'diagram as PNG' : 'Mermaid code';
                const message = `Failed to copy ${action}: ${error instanceof Error ? error.message : error}`;
                console.error(message, error);
                mermaidCopyErrorHandler?.(message, 'error');
            }
        },
    });
}

const hljsLanguageAliases = {
    'c++': 'cpp',
    'c#': 'csharp',
    'f#': 'fsharp',
    'objective-c': 'objectivec',
    'obj-c': 'objectivec',
    'sh': 'bash',
    'shell': 'bash',
    'docker': 'dockerfile',
    'yml': 'yaml',
};

function normalizeLanguageName(language) {
    const cleaned = String(language || '').trim().toLowerCase();
    if (!cleaned) {
        return '';
    }
    return hljsLanguageAliases[cleaned] || cleaned;
}

async function ensureHighlightLanguage(language) {
    const normalized = normalizeLanguageName(language);
    if (!normalized) {
        return false;
    }

    if (hljs.getLanguage(normalized)) {
        return true;
    }

    const loaderPath = Object.keys(hljsLanguageLoaders).find((path) => path.endsWith(`/${normalized}.js`));
    if (!loaderPath) {
        return false;
    }

    try {
        const module = await hljsLanguageLoaders[loaderPath]();
        if (module && typeof module.default === 'function') {
            hljs.registerLanguage(normalized, module.default);
            return true;
        }
    } catch (err) {
        console.warn(`Unable to load highlight.js language: ${normalized}`, err);
    }

    return false;
}

function getBlockLanguage(block) {
    const langClass = Array.from(block.classList).find((name) => name.startsWith('language-'));
    if (!langClass) {
        return '';
    }
    return normalizeLanguageName(langClass.slice('language-'.length));
}

// Initialize Mermaid
mermaid.initialize({
    startOnLoad: false,
    theme: 'dark',
    darkMode: true,
    securityLevel: 'loose',
});

// Configure marked with GFM heading IDs
export function configureMarked() {
    marked.use(gfmHeadingId({}));
}

/**
 * Regular expressions for Wails URLs
 */
const rxWailsUrl = /^(?:(?:wails:\/\/(?:wails|localhost|wails\.localhost)|https?:\/\/wails\.localhost)(?::[0-9]+)?\/)/;
const rxBookmark = /^(?:(?:wails:\/\/(?:wails|localhost|wails\.localhost)|https?:\/\/wails\.localhost)(?::[0-9]+)?\/)#/;

/**
 * Render Mermaid diagrams in a container
 * @param {HTMLElement} container - The container element to search for mermaid code blocks
 */
export async function renderMermaidDiagrams(container) {
    const mermaidBlocks = container.querySelectorAll('pre code.language-mermaid');
    
    if (mermaidBlocks.length === 0) {
        return;
    }
    
    // Replace code blocks with pre-rendered mermaid content
    let diagramIndex = 0;
    for (const block of mermaidBlocks) {
        const pre = block.parentElement;
        const mermaidCode = block.textContent;
        
        try {
            // Generate unique ID for this diagram
            const id = `mermaid-diagram-${Date.now()}-${diagramIndex++}`;
            
            // Render the diagram using mermaid.render()
            const { svg } = await mermaid.render(id, mermaidCode);
            
            // Create a container div for the rendered SVG
            const mermaidDiv = document.createElement('div');
            mermaidDiv.className = 'mermaid-diagram';
            mermaidDiv.innerHTML = svg;
            mermaidSources.set(mermaidDiv, mermaidCode);
            mermaidDiv.addEventListener('contextmenu', (event) => {
                showMermaidContextMenu(event, mermaidDiv.querySelector('svg'), mermaidCode);
            }, true);
            
            // Replace the pre block with the rendered diagram
            pre.replaceWith(mermaidDiv);
        } catch (err) {
            // If rendering fails, show error in place
            console.error('Mermaid rendering error:', err);
            const errorDiv = document.createElement('div');
            errorDiv.className = 'mermaid-error';
            errorDiv.style.color = 'var(--error)';
            errorDiv.style.padding = '10px';
            errorDiv.style.border = '1px solid var(--error)';
            errorDiv.style.borderRadius = '4px';
            errorDiv.style.marginBottom = '10px';
            errorDiv.textContent = `Mermaid diagram error: ${err.message || err}`;
            pre.replaceWith(errorDiv);
        }
    }
}

/**
 * Apply syntax highlighting to all code blocks in a container
 * @param {HTMLElement} container - The container element to search for code blocks
 */
export async function applySyntaxHighlighting(container) {
    const blocks = Array.from(container.querySelectorAll('pre code'));
    const languages = new Set();

    blocks.forEach((block) => {
        const language = getBlockLanguage(block);
        if (language) {
            languages.add(language);
        }
    });

    await Promise.all(Array.from(languages).map((language) => ensureHighlightLanguage(language)));

    blocks.forEach((block) => {
        const language = getBlockLanguage(block);
        
        // Skip mermaid blocks - they'll be handled separately
        if (language === 'mermaid') {
            return;
        }
        
        if (!language || hljs.getLanguage(language)) {
            hljs.highlightElement(block);
            return;
        }

        const highlighted = hljs.highlightAuto(block.textContent || '');
        block.classList.add('hljs');
        block.innerHTML = highlighted.value;
    });
}

const NOTES_ASSET_ENDPOINT = '/__asset';

export function notesAssetURL(path) {
    const windowID = globalThis.window?.ttyphoonNotesWindow?.id;
    const windowQuery = windowID ? `&window=${encodeURIComponent(windowID)}` : '';
    return `${NOTES_ASSET_ENDPOINT}?path=${encodeURIComponent(path)}${windowQuery}`;
}

/**
 * Point images at the Go asset handler so the webview streams them itself.
 * Reading them back as base64 over the bridge put whole files on the main thread.
 * @param {HTMLElement} container - The container element to search for images
 */
export function processWailsImages(container) {
    const images = container.querySelectorAll('img');

    for (const img of images) {
        if (img.dataset.assetResolved === 'true') {
            continue;
        }

        const source = img.getAttribute('src') || img.src;
        const resolvedSource = img.src;
        if (!rxWailsUrl.test(source) && !rxWailsUrl.test(resolvedSource)) {
            continue;
        }

        const raw = rxWailsUrl.test(source) ? source.replace(rxWailsUrl, '') : source;
        img.dataset.assetResolved = 'true';

        // Already rewritten on an earlier pass over the same nodes.
        if (raw.startsWith(NOTES_ASSET_ENDPOINT.slice(1))) {
            continue;
        }

        let path = raw;
        try {
            path = decodeURIComponent(raw);
        } catch {
            // Malformed percent-escapes: keep the literal value.
        }

        img.dataset.originalFilename = path.split('/').pop() || 'Image';
        img.src = notesAssetURL(path);
    }
}

function parseImageSizeToken(token) {
    const normalized = String(token || '').trim().toLowerCase();
    if (!normalized) {
        return null;
    }

    const percentMatch = normalized.match(/^(\d+(?:\.\d+)?)%$/);
    if (percentMatch) {
        return {
            unit: '%',
            value: Number(percentMatch[1]),
        };
    }

    const pxMatch = normalized.match(/^(\d+(?:\.\d+)?)px$/);
    if (pxMatch) {
        return {
            unit: 'px',
            value: Number(pxMatch[1]),
        };
    }

    return null;
}

export function parseMarkdownImageAltSizing(rawAlt) {
    const alt = String(rawAlt || '');
    const separatorIndex = alt.indexOf(':');
    if (separatorIndex < 0) {
        return {
            altText: alt,
            sizing: null,
        };
    }

    const token = alt.slice(separatorIndex + 1);
    const sizing = parseImageSizeToken(token);
    if (!sizing) {
        return {
            altText: alt,
            sizing: null,
        };
    }

    return {
        altText: alt.slice(0, separatorIndex),
        sizing,
    };
}

export function applyMarkdownImageAltSizing(container) {
    if (!container) {
        return;
    }

    const images = container.querySelectorAll('img');
    images.forEach((img) => {
        const { altText, sizing } = parseMarkdownImageAltSizing(img.alt);

        // Preserve only the descriptive alt text before any optional sizing suffix.
        img.alt = altText;
        img.style.width = 'auto';
        img.style.height = 'auto';

        if (!sizing) {
            img.style.maxWidth = '100%';
            img.style.maxHeight = 'none';
            return;
        }

        if (sizing.unit === '%') {
            img.style.maxWidth = `min(100%, ${sizing.value}vw)`;
            img.style.maxHeight = `${sizing.value}vh`;
            return;
        }

        img.style.maxWidth = `min(100%, ${sizing.value}px)`;
        img.style.maxHeight = `${sizing.value}px`;
    });
}

export function enableFullscreenImages(container) {
    const images = container.querySelectorAll('img');
    images.forEach((img) => {
        if (img.dataset.fullscreenBound === 'true') {
            return;
        }

        img.dataset.fullscreenBound = 'true';
        img.style.cursor = 'zoom-in';
        img.addEventListener('click', (e) => {
            e.preventDefault();

            const sourceWidth = img.naturalWidth || img.width || 0;
            const sourceHeight = img.naturalHeight || img.height || 0;
            showFullscreenImageOverlay({
                dataURL: img.src,
                sourceWidth,
                sourceHeight,
            });
        });
    });
}

/**
 * Enable fullscreen viewing for Mermaid diagrams
 * @param {HTMLElement} container - The container element to search for mermaid diagrams
 */
export function enableFullscreenMermaidDiagrams(container) {
    const diagrams = container.querySelectorAll('.mermaid-diagram');
    diagrams.forEach((diagram) => {
        if (diagram.dataset.fullscreenBound === 'true') {
            return;
        }

        diagram.dataset.fullscreenBound = 'true';
        diagram.style.cursor = 'zoom-in';
        diagram.addEventListener('click', (e) => {
            e.preventDefault();

            const svg = diagram.querySelector('svg');
            if (!svg) {
                console.error('No SVG found in mermaid diagram');
                return;
            }

            // Get SVG dimensions from viewBox or attributes
            const viewBox = svg.viewBox?.baseVal;
            const width = viewBox?.width || svg.width?.baseVal?.value || parseInt(svg.getAttribute('width')) || 800;
            const height = viewBox?.height || svg.height?.baseVal?.value || parseInt(svg.getAttribute('height')) || 600;

            // Clone SVG and ensure it has proper dimensions
            const clonedSvg = svg.cloneNode(true);
            if (!clonedSvg.getAttribute('width')) {
                clonedSvg.setAttribute('width', width);
            }
            if (!clonedSvg.getAttribute('height')) {
                clonedSvg.setAttribute('height', height);
            }
            // Preserve viewBox
            if (viewBox && !clonedSvg.getAttribute('viewBox')) {
                clonedSvg.setAttribute('viewBox', `${viewBox.x} ${viewBox.y} ${viewBox.width} ${viewBox.height}`);
            }

            showFullscreenImageOverlay({
                svgElement: clonedSvg,
                sourceWidth: Math.round(width),
                sourceHeight: Math.round(height),
                onContextMenu: mermaidSources.has(diagram)
                    ? (event, fullscreenSvg) => showMermaidContextMenu(event, fullscreenSvg, mermaidSources.get(diagram))
                    : undefined,
            });
        });
    });
}

/**
 * Attach the shared "open hyperlink" behaviour to an anchor. Left-click uses
 * the default handler; middle-click and Command-click open HTTP(S) pages in a
 * new Wails window.
 * Used by regular markdown links and custom-regex auto-hyperlinks alike so the
 * click logic stays consolidated in one place.
 * @param {HTMLAnchorElement} a - The anchor to wire up
 */
export function attachHyperlinkOpenHandlers(a) {
    if (a.dataset.hyperlinkOpenBound === 'true') {
        return;
    }
    a.dataset.hyperlinkOpenBound = 'true';
    a.addEventListener('click', (e) => {
        e.preventDefault();
        if (e.metaKey && (a.protocol === 'http:' || a.protocol === 'https:')) {
            void OpenURLInNewWindow(a.href).catch((err) => {
                console.error('Unable to open link in a new window:', err);
            });
            return;
        }
        HyperlinkOpenWithDefault(a.href);
    });
    a.addEventListener('auxclick', (e) => {
        if (e.button === 1) {
            e.preventDefault();
            if (a.protocol === 'http:' || a.protocol === 'https:') {
                void OpenURLInNewWindow(a.href).catch((err) => {
                    console.error('Unable to open link in a new window:', err);
                });
            } else {
                HyperlinkOpenWithDefault(a.href);
            }
        }
    });
}

/**
 * Process all links in a container, handling external links and bookmarks
 * @param {HTMLElement} container - The container element to search for links
 * @param {Object} options - Link handling options
 * @param {boolean} options.enableBookmarks - Enable in-document bookmark scrolling
 */
export function processLinks(container, options = {}) {
    const { enableBookmarks = false } = options;

    container.querySelectorAll('a').forEach(a => {
        // Streamed content persists across renders, so guard against binding the
        // same anchor twice and firing its handler more than once per click.
        if (a.dataset.linkProcessed === 'true') {
            return;
        }
        a.dataset.linkProcessed = 'true';

        const rawHref = a.getAttribute('href') || '';
        const isHashOnly = rawHref.startsWith('#');
        const isBookmark = isHashOnly || a.href.match(rxBookmark);

        if (enableBookmarks && isBookmark) {
            const id = isHashOnly ? rawHref.slice(1) : a.href.replace(rxBookmark, '');
            if (!id) {
                return;
            }

            a.addEventListener('click', (e) => {
                e.preventDefault();
                const safeId = typeof CSS !== 'undefined' && CSS.escape ? CSS.escape(id) : id;
                const target = container.querySelector(`#${safeId}`);
                if (target) {
                    target.scrollIntoView({ behavior: 'smooth', block: 'start' });
                }
            });
            return;
        }

        if (rawHref.startsWith('ttyphoon://ai-tool-permission')) {
            // AI access-request link — dispatch a custom event carrying the
            // request id and the chosen decision so notes.js can resolve it.
            const qStart = rawHref.indexOf('?');
            const params = new URLSearchParams(qStart !== -1 ? rawHref.slice(qStart + 1) : '');
            const requestId = params.get('request') || '';
            const decision = params.get('decision') || '';
            a.addEventListener('click', (e) => {
                e.preventDefault();
                a.dispatchEvent(new CustomEvent('ttyphoon-ai-tool-permission', {
                    detail: { requestId, decision, anchor: a },
                    bubbles: true,
                    composed: true,
                }));
            });
            return;
        }

        if (rawHref.startsWith('ttyphoon://ai-user-question')) {
            const qStart = rawHref.indexOf('?');
            const params = new URLSearchParams(qStart !== -1 ? rawHref.slice(qStart + 1) : '');
            const requestId = params.get('request') || '';
            const answer = params.get('answer') || '';
            const mode = params.get('mode') || '';
            a.addEventListener('click', (e) => {
                e.preventDefault();
                a.dispatchEvent(new CustomEvent('ttyphoon-ai-user-question', {
                    detail: { requestId, answer, mode, anchor: a },
                    bubbles: true,
                    composed: true,
                }));
            });
            return;
        }

        if (rawHref.startsWith('ttyphoon://ai')) {
            // AI prompt link — parse query string params and dispatch a custom event.
            // Example: ttyphoon://ai?prompt=Summarise%20this&tools=jira
            const qStart = rawHref.indexOf('?');
            const params = new URLSearchParams(qStart !== -1 ? rawHref.slice(qStart + 1) : '');
            const prompt = params.get('prompt') || '';
            a.addEventListener('click', (e) => {
                e.preventDefault();
                const detail = { prompt };
                params.forEach((value, key) => { if (key !== 'prompt') detail[key] = value; });
                a.dispatchEvent(new CustomEvent('ttyphoon-ai-prompt', {
                    detail,
                    bubbles: true,
                    composed: true,
                }));
            });
            return;
        }

        // Other ttyphoon:// schemes are handled by the application
        if (rawHref.startsWith('ttyphoon://')) {
            return;
        }

        if (!a.href.match(rxWailsUrl)) {
            attachHyperlinkOpenHandlers(a);
        }
    });
}

function getCachedCustomRegexps() {
    return Promise.resolve(GetCustomRegexp?.() || []);
}

export async function autoHyperlink(container) {
    const customRegexps = await getCachedCustomRegexps() || [];

    if (!customRegexps || customRegexps.length === 0) {
        return;
    }

    for (const custom of customRegexps) {
        if (!custom.pattern || !custom.link) {
            continue;
        }

        let regex;
        try {
            regex = new RegExp(custom.pattern, 'g');
        } catch (err) {
            console.warn('Invalid custom regexp:', custom.pattern, err);
            continue;
        }

        const walker = document.createTreeWalker(
            container,
            NodeFilter.SHOW_TEXT,
            null,
            false
        );

        const nodesToProcess = [];
        let node;
        while ((node = walker.nextNode())) {
            let parent = node.parentNode;
            let insideLink = false;
            while (parent) {
                if (parent.tagName === 'A') {
                    insideLink = true;
                    break;
                }
                parent = parent.parentNode;
            }

            if (!insideLink && regex.test(node.textContent)) {
                regex.lastIndex = 0;
                nodesToProcess.push(node);
            }
        }

        nodesToProcess.forEach((textNode) => {
            const text = textNode.textContent;
            const parts = [];
            let lastIndex = 0;
            let match;

            regex.lastIndex = 0;
            while ((match = regex.exec(text)) !== null) {
                if (match.index > lastIndex) {
                    parts.push(document.createTextNode(text.substring(lastIndex, match.index)));
                }

                const matchedText = match[0];
                const link = matchedText.replace(new RegExp(custom.pattern), custom.link);
                const a = document.createElement('a');
                a.href = link;
                a.textContent = matchedText;
                attachHyperlinkOpenHandlers(a);
                parts.push(a);

                lastIndex = regex.lastIndex;
            }

            if (lastIndex < text.length) {
                parts.push(document.createTextNode(text.substring(lastIndex)));
            }

            const fragment = document.createDocumentFragment();
            parts.forEach(part => fragment.appendChild(part));
            textNode.parentNode.replaceChild(fragment, textNode);
        });
    }
}

/**
 * Complete markdown processing pipeline - applies all common transformations
 * @param {HTMLElement} container - The container element with rendered markdown
 * @param {{syntaxHighlighting?: boolean}} [options] - Set syntaxHighlighting false to leave code blocks unstyled
 */
/**
 * Complete markdown processing pipeline - applies all common transformations
 * @param {HTMLElement} container - The container element with rendered markdown
 * @param {{syntaxHighlighting?: boolean, autoHyperlink?: boolean}} [options] - Set syntaxHighlighting false to leave code blocks unstyled; set autoHyperlink false to skip the custom-regexp text-node scan
 */
export async function processMarkdownContainer(container, options = {}) {
    if (options.mermaid !== false) {
        await renderMermaidDiagrams(container);
        enableFullscreenMermaidDiagrams(container);
    }
    if (options.syntaxHighlighting !== false) {
        await applySyntaxHighlighting(container);
    }
    processWailsImages(container);
    applyMarkdownImageAltSizing(container);
    enableFullscreenImages(container);
    processLinks(container, { enableBookmarks: true });
    if (options.autoHyperlink !== false) {
        await autoHyperlink(container);
    }
}

/**
 * Parse markdown and apply all processing
 * @param {string} markdown - The markdown text to parse
 * @param {HTMLElement} container - The container element to render into
 */
export async function renderMarkdownWithProcessing(markdown, container) {
    configureMarked();
    container.innerHTML = marked.parse(markdown);
    await processMarkdownContainer(container);
}
