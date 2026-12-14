// Open Notes documents (ADR 0100 decision 4). A NotesDocument holds the state
// that belongs to a file rather than to the view showing it, and is shared by
// every view of that file.

import { createDocumentBuffer } from './notes_document_buffer';

const PROJECT_PREFIX = '$PROJECT';

function cleanAbsolutePath(path) {
    const parts = [];
    for (const part of path.split('/')) {
        if (!part || part === '.') continue;
        if (part === '..') parts.pop();
        else parts.push(part);
    }
    return `/${parts.join('/')}`;
}

export function isRemoteNotesPath(path) {
    return path.startsWith('/') || path === '$PROJECT' || path.startsWith('$PROJECT/')
        || path === '$HOME' || path.startsWith('$HOME/');
}

// location is an opaque connection identity; an empty location is local.
export function notesDocumentPath(path, project = '', location = '', context = null) {
    const notesPath = String(path || '');
    if (!notesPath) return '';
    let key = notesPath;
    const aliases = [
        [PROJECT_PREFIX, project || context?.projectRoot],
        ['$HOME', location && context?.remoteHome],
        ['$NOTES', context?.userNotes],
        ['$GLOBAL', context?.globalNotes],
    ];
    for (const [prefix, root] of aliases) {
        if (root && (notesPath === prefix || notesPath.startsWith(`${prefix}/`))) {
            key = `${String(root).replace(/\/+$/, '')}/${notesPath.slice(prefix.length).replace(/^\/+/, '')}`;
            break;
        }
    }
    if (key.startsWith('/')) key = cleanAbsolutePath(key);
    else if ((!location || !isRemoteNotesPath(notesPath)) && /^[A-Za-z]:[\\/]/.test(key)) {
        key = key.slice(0, 2) + cleanAbsolutePath(key.slice(2).replaceAll('\\', '/'));
    }
    return key;
}

export function notesDocumentKey(path, project = '', location = '', context = null) {
    const notesPath = String(path || '');
    const key = notesDocumentPath(notesPath, project, location, context);
    if (!key) return '';
    return location && isRemoteNotesPath(notesPath)
        ? `\0ssh:${JSON.stringify([String(location), key])}`
        : key;
}

export function createNotesDocument({ path, project = '', location = '', context = null, unavailable = false, uri = '', fileType = 'markdown', buffer } = {}) {
    const documentLocation = isRemoteNotesPath(String(path || '')) ? String(location || '') : '';
    return {
        key: notesDocumentKey(path, project, documentLocation, context),
        path: String(path || ''),
        project: String(project || ''),
        location: documentLocation,
        context: context ? { ...context } : null,
        unavailable: Boolean(unavailable),
        uri: String(uri || ''),
        fileType,
        buffer: buffer || createDocumentBuffer(),
        // The document's Monaco model, created when a view first shows it.
        editorModel: null,
        dirty: false,
        // The file changed on disk while the document had unsaved edits, and
        // the user has not yet chosen which version to keep. Nothing saves it
        // automatically until they do.
        conflicted: false,
        // The file was deleted while the document had unsaved edits. Saving
        // explicitly recreates it; nothing saves it automatically.
        deleted: false,
        autosaveTimer: null,
        lspOpenFile: '',
        lspChangeTimer: null,
        typosOpenFile: '',
        typosChangeTimer: null,
        jupyterCodeBlocks: {},
        jupyterBlockCounter: 0,
        // Block ID to the run ID of its run in progress on the backend.
        runningJupyterBlocks: new Map(),
        // Block ID to the output lines of its latest run ({ text, isError }),
        // kept so output survives re-rendering and switching tabs.
        jupyterOutputs: new Map(),
        // Find in the document (ADR 0100 question 10).
        findQuery: '',
        findMatches: [],
        findCurrentIndex: -1,
        findDocLastExecutedSignature: '',
    };
}

const DOCUMENT_TIMERS = ['autosaveTimer', 'lspChangeTimer', 'typosChangeTimer'];

// create builds new documents (default createNotesDocument). onClose runs after
// a document leaves the registry, to release what it holds elsewhere (LSP
// registrations, kernels). Its result is returned by close().
export function createNotesDocumentRegistry({ create = createNotesDocument, onClose } = {}) {
    const documents = new Map();

    function get(path, project = '', location = '', context = null) {
        return documents.get(notesDocumentKey(path, project, location, context)) || null;
    }

    // Opening a document that is already open returns the existing record, so
    // every view of a file shares one document. Fields only apply to new ones.
    function open(path, fields = {}) {
        const existing = get(path, fields.project, fields.location, fields.context);
        if (existing) {
            return existing;
        }
        const doc = create({ ...fields, path });
        if (!doc.key) {
            throw new Error('NotesDocument needs a path');
        }
        documents.set(doc.key, doc);
        return doc;
    }

    function close(docOrPath, project = '', location = '', context = null) {
        const doc = typeof docOrPath === 'object' && docOrPath
            ? docOrPath
            : get(docOrPath, project, location, context);
        if (!doc || documents.get(doc.key) !== doc) {
            return undefined;
        }
        documents.delete(doc.key);
        for (const timer of DOCUMENT_TIMERS) {
            if (doc[timer]) {
                clearTimeout(doc[timer]);
                doc[timer] = null;
            }
        }
        return onClose ? onClose(doc) : undefined;
    }

    // Moves an open document to a new path, as when its file is renamed. A
    // different document already open at that path is closed first, as the
    // rename replaced its file.
    function move(doc, path, project = doc.project, location = doc.location) {
        if (!doc || documents.get(doc.key) !== doc) {
            return undefined;
        }
        const targetLocation = isRemoteNotesPath(String(path || '')) ? String(location || '') : '';
        if (doc.location !== targetLocation) {
            throw new Error('Moving documents between locations is not supported');
        }
        const key = notesDocumentKey(path, project, doc.location, doc.context);
        const replaced = documents.get(key);
        const closed = replaced && replaced !== doc ? close(replaced) : undefined;
        documents.delete(doc.key);
        doc.path = String(path || '');
        doc.project = String(project || '');
        doc.key = key;
        documents.set(key, doc);
        return closed;
    }

    return {
        open,
        get,
        close,
        move,
        has: (path, project = '', location = '', context = null) => Boolean(get(path, project, location, context)),
        list: () => [...documents.values()],
        get size() {
            return documents.size;
        },
    };
}
