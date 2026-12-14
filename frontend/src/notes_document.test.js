import { describe, expect, it, vi } from 'vitest';
import { createNotesDocumentRegistry, notesDocumentKey } from './notes_document';

describe('notesDocumentKey', () => {
    it('qualifies $PROJECT paths with the project root', () => {
        expect(notesDocumentKey('$PROJECT/src/a.go', '/work/one/')).toBe('/work/one/src/a.go');
        expect(notesDocumentKey('$PROJECT/src/a.go', '/work/two')).toBe('/work/two/src/a.go');
        expect(notesDocumentKey('$PROJECTS/a.go', '/work/one')).toBe('$PROJECTS/a.go');
        expect(notesDocumentKey('$NOTES/a.md', '/work/one')).toBe('$NOTES/a.md');
    });

    it('separates remote connection identities but keeps local notes shared', () => {
        const local = notesDocumentKey('$PROJECT/a.md', '/work');
        const first = notesDocumentKey('$PROJECT/a.md', '/work', 'first');
        expect(first).not.toBe(local);
        expect(first).not.toBe(notesDocumentKey('$PROJECT/a.md', '/work', 'second'));
        expect(first).toBe(notesDocumentKey('/work/a.md', '', 'first'));
        expect(notesDocumentKey('$GLOBAL/a.md', '/work', 'first'))
            .toBe(notesDocumentKey('$GLOBAL/a.md', '/work', 'second'));
        expect(notesDocumentKey('$NOTES/a.md', '/work', 'first')).toBe('$NOTES/a.md');
        expect(notesDocumentKey('$HOME/a.md', '/work', 'first'))
            .not.toBe(notesDocumentKey('$HOME/a.md', '/work', 'second'));
    });

    it('identifies remote aliases and local workspace roots by their resolved paths', () => {
        const context = { remoteHome: '/home/user', projectRoot: '/', userNotes: '/notes/one', globalNotes: '/notes/global' };
        expect(notesDocumentKey('$HOME/a.md', '/', 'first', context))
            .toBe(notesDocumentKey('/home/user/a.md', '/', 'first', context));
        expect(notesDocumentKey('$PROJECT/a.md', '/', 'first', context))
            .toBe(notesDocumentKey('/a.md', '/', 'first', context));
        expect(notesDocumentKey('$PROJECT/dir/../a.md', '/', 'first', context))
            .toBe(notesDocumentKey('/a.md', '/', 'first', context));
        expect(notesDocumentKey('$NOTES/a.md', '/', 'first', context))
            .toBe(notesDocumentKey('/notes/one/a.md', '', '', context));
        expect(notesDocumentKey('$NOTES/a.md', '/', 'first', context))
            .not.toBe(notesDocumentKey('$NOTES/a.md', '/', 'first', { ...context, userNotes: '/notes/two' }));
        expect(notesDocumentKey('$HOME/a.md', '/', 'first', context))
            .not.toBe(notesDocumentKey('/home/user/a.md', '/', 'second', context));
    });
});

describe('createNotesDocumentRegistry', () => {
    it('shares one document per file and keeps project files apart', () => {
        const registry = createNotesDocumentRegistry();
        const notes = registry.open('$NOTES/a.md', { fileType: 'markdown' });

        expect(registry.open('$NOTES/a.md', { fileType: 'code' })).toBe(notes);
        expect(notes.fileType).toBe('markdown');

        const one = registry.open('$PROJECT/a.go', { project: '/work/one' });
        const two = registry.open('$PROJECT/a.go', { project: '/work/two' });
        expect(two).not.toBe(one);
        expect(registry.get('$PROJECT/a.go', '/work/one')).toBe(one);
        expect(registry.size).toBe(3);
    });

    it('keeps text separately for each document', () => {
        const registry = createNotesDocumentRegistry();
        const a = registry.open('$NOTES/a.md');
        const b = registry.open('$NOTES/b.md');

        a.buffer.setValue('alpha');
        b.buffer.setValue('beta');

        expect(registry.get('$NOTES/a.md').buffer.getValue()).toBe('alpha');
        expect(registry.get('$NOTES/b.md').buffer.getValue()).toBe('beta');
    });

    it('retains the connection identity captured when a document opens', () => {
        const registry = createNotesDocumentRegistry();
        const first = registry.open('$PROJECT/a.md', { project: '/work', location: 'first' });
        const second = registry.open('$PROJECT/a.md', { project: '/work', location: 'second' });
        expect(first).not.toBe(second);
        expect(registry.get('$PROJECT/a.md', '/work', 'first')).toBe(first);
        registry.move(first, '$PROJECT/b.md');
        expect(registry.get('$PROJECT/b.md', '/work', 'first')).toBe(first);
        expect(first.location).toBe('first');
        expect(registry.get('$PROJECT/a.md', '/work', 'second')).toBe(second);
        expect(() => registry.move(first, '$GLOBAL/b.md')).toThrow('between locations');
        const global = registry.open('$GLOBAL/a.md', { location: 'first' });
        expect(global).toBe(registry.open('$GLOBAL/a.md', { location: 'second' }));
        expect(() => registry.move(global, '$PROJECT/c.md', '/work', 'first')).toThrow('between locations');
    });

    it('reuses documents opened through equivalent aliases in the same location', () => {
        const registry = createNotesDocumentRegistry();
        const context = { projectRoot: '/work', remoteHome: '/home/user' };
        const doc = registry.open('$PROJECT/a.md', { project: '/work', location: 'first', context });
        expect(registry.open('/work/dir/../a.md', { location: 'first', context })).toBe(doc);
        expect(registry.open('/work/a.md', { location: 'second', context })).not.toBe(doc);
    });

    it('reuses local Windows notes even when opened from a remote context', () => {
        const registry = createNotesDocumentRegistry();
        const context = { userNotes: 'C:\\notes', remoteLocation: 'first' };
        const doc = registry.open('$NOTES/a.md', { location: 'first', context });
        expect(registry.open('$NOTES/a.md', { location: 'first', context })).toBe(doc);
        expect(registry.open('C:\\notes\\a.md', { context })).toBe(doc);
    });

    it('clears pending timers and releases the document once on close', async () => {
        vi.useFakeTimers();
        try {
            const onClose = vi.fn(() => 'released');
            const registry = createNotesDocumentRegistry({ onClose });
            const doc = registry.open('$NOTES/a.md');
            const autosave = vi.fn();
            const lspChange = vi.fn();
            doc.autosaveTimer = setTimeout(autosave, 100);
            doc.lspChangeTimer = setTimeout(lspChange, 100);

            expect(registry.close('$NOTES/a.md')).toBe('released');
            expect(registry.close(doc)).toBeUndefined();
            vi.advanceTimersByTime(200);

            expect(onClose).toHaveBeenCalledTimes(1);
            expect(onClose).toHaveBeenCalledWith(doc);
            expect(autosave).not.toHaveBeenCalled();
            expect(lspChange).not.toHaveBeenCalled();
            expect(registry.has('$NOTES/a.md')).toBe(false);
            expect(registry.open('$NOTES/a.md')).not.toBe(doc);
        } finally {
            vi.useRealTimers();
        }
    });

    it('moves a document to its new path, closing a document it replaces', () => {
        const onClose = vi.fn();
        const registry = createNotesDocumentRegistry({ onClose });
        const doc = registry.open('$PROJECT/a.md', { project: '/work' });
        const replaced = registry.open('$PROJECT/b.md', { project: '/work' });

        registry.move(doc, '$PROJECT/b.md');

        expect(onClose).toHaveBeenCalledExactlyOnceWith(replaced);
        expect(doc).toMatchObject({ path: '$PROJECT/b.md', project: '/work', key: '/work/b.md' });
        expect(registry.get('$PROJECT/b.md', '/work')).toBe(doc);
        expect(registry.has('$PROJECT/a.md', '/work')).toBe(false);
        expect(registry.size).toBe(1);
    });
});
