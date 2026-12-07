import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react';
import { EditorContent, useEditor, type Editor } from '@tiptap/react';
import StarterKit from '@tiptap/starter-kit';
import Highlight from '@tiptap/extension-highlight';
import Placeholder from '@tiptap/extension-placeholder';
import Table from '@tiptap/extension-table';
import TableRow from '@tiptap/extension-table-row';
import TableCell from '@tiptap/extension-table-cell';
import TableHeader from '@tiptap/extension-table-header';
import type { JSONContent } from '@tiptap/core';
import {
  Bold,
  Check,
  CheckCircle2,
  Code,
  Download,
  Heading1,
  Heading2,
  Heading3,
  Highlighter,
  Italic,
  List,
  ListOrdered,
  MessageSquare,
  Pencil,
  Plus,
  Quote,
  Redo2,
  Sparkles,
  Table2,
  Trash2,
  Undo2,
  X,
} from 'lucide-react';
import type { CommentRecord, EditorAPI, EditorProps } from '../types';

interface Suggestion {
  id: string;
  author: string;
  originalText: string;
  suggestedText: string;
  status: 'pending' | 'accepted' | 'rejected';
  from?: number;
  to?: number;
}

interface DocTab {
  version: number;
  id: string;
  name: string;
  content: JSONContent;
  suggestions?: Suggestion[];
  [key: string]: unknown;
}

interface DocMeta {
  version: number;
  name: string;
  activeTab: string;
  tabs: string[];
  [key: string]: unknown;
}

type SaveState = 'saved' | 'saving' | 'error';

const buttonClass = 'inline-flex items-center gap-1.5 rounded-md border border-[var(--studio-border)] bg-[var(--studio-surface-2)] px-2.5 py-1.5 text-xs font-medium text-[var(--studio-ink)] hover:bg-[var(--studio-border)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--studio-accent)]';
const iconButtonClass = 'inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-md border border-[var(--studio-border)] bg-[var(--studio-surface-2)] text-[var(--studio-ink)] hover:bg-[var(--studio-border)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--studio-accent)]';
const inputClass = 'w-full rounded-md border border-[var(--studio-border)] bg-[var(--studio-bg)] px-2.5 py-1.5 text-sm text-[var(--studio-ink)] outline-none focus:border-[var(--studio-accent)]';

function uniqueId(): string {
  return globalThis.crypto?.randomUUID?.() ?? `id-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 8)}`;
}

function emptyContent(title = 'Untitled'): JSONContent {
  return {
    type: 'doc',
    content: [
      { type: 'heading', attrs: { level: 1 }, content: [{ type: 'text', text: title }] },
      { type: 'paragraph' },
    ],
  };
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function normalizeMeta(input: unknown): DocMeta {
  const raw = isRecord(input) ? input : {};
  const tabs = Array.isArray(raw.tabs)
    ? raw.tabs.flatMap((tab) => typeof tab === 'string' ? [tab] : isRecord(tab) && typeof tab.id === 'string' ? [tab.id] : [])
    : [];
  return {
    ...raw,
    version: typeof raw.version === 'number' ? raw.version : 1,
    name: typeof raw.name === 'string' ? raw.name : 'Document',
    activeTab: typeof raw.activeTab === 'string' ? raw.activeTab : tabs[0] ?? 'main',
    tabs: tabs.length ? tabs : ['main'],
  };
}

function normalizeTab(input: unknown, id: string): DocTab {
  const raw = isRecord(input) ? input : {};
  return {
    ...raw,
    version: typeof raw.version === 'number' ? raw.version : 1,
    id: typeof raw.id === 'string' ? raw.id : id,
    name: typeof raw.name === 'string' ? raw.name : id,
    content: isRecord(raw.content) ? raw.content as JSONContent : emptyContent(id),
    suggestions: Array.isArray(raw.suggestions) ? raw.suggestions.filter(isRecord).map((suggestion) => ({
      id: String(suggestion.id ?? uniqueId()),
      author: String(suggestion.author ?? 'Agent'),
      originalText: String(suggestion.originalText ?? ''),
      suggestedText: String(suggestion.suggestedText ?? ''),
      status: suggestion.status === 'accepted' || suggestion.status === 'rejected' ? suggestion.status : 'pending',
      ...(typeof suggestion.from === 'number' ? { from: suggestion.from } : {}),
      ...(typeof suggestion.to === 'number' ? { to: suggestion.to } : {}),
    })) : [],
  };
}

function replaceSuggestionText(editor: Editor, originalText: string, suggestedText: string, range?: { from: number; to: number }): boolean {
  if (
    range
    && range.from >= 0
    && range.to > range.from
    && range.to <= editor.state.doc.content.size
    && editor.state.doc.textBetween(range.from, range.to, ' ') === originalText
  ) {
    editor.chain().focus().setTextSelection({ from: range.from, to: range.to }).insertContent({ type: 'text', text: suggestedText }).run();
    return true;
  }
  if (!originalText) return false;
  let replaced = false;
  editor.state.doc.descendants((node, position) => {
    if (replaced || !node.isText || !node.text) return !replaced;
    const index = node.text.indexOf(originalText);
    if (index < 0) return true;
    const from = position + index;
    const to = from + originalText.length;
    editor.chain().focus().setTextSelection({ from, to }).insertContent({ type: 'text', text: suggestedText }).run();
    replaced = true;
    return false;
  });
  return replaced;
}

export function DocsEditor({ artifact, comments, revision, api, readOnly = false, onOpenExport, onSelectComment }: EditorProps) {
  const [meta, setMeta] = useState<DocMeta | null>(null);
  const metaRef = useRef<DocMeta | null>(null);
  const [tabs, setTabs] = useState<Record<string, DocTab>>({});
  const tabsRef = useRef<Record<string, DocTab>>({});
  const [activeTabId, setActiveTabId] = useState('');
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [saveState, setSaveState] = useState<SaveState>('saved');
  const [renameTab, setRenameTab] = useState<{ id: string; name: string } | null>(null);
  const tabSaveQueue = useRef<Promise<void>>(Promise.resolve());
  const metaSaveQueue = useRef<Promise<void>>(Promise.resolve());
  const loadedRevision = useRef(revision);

  const updateTabs = useCallback((next: Record<string, DocTab>) => {
    tabsRef.current = next;
    setTabs(next);
  }, []);

  const updateMeta = useCallback((next: DocMeta) => {
    metaRef.current = next;
    setMeta(next);
  }, []);

  const queueTabSave = useCallback((tab: DocTab) => {
    setSaveState('saving');
    const task = tabSaveQueue.current.catch(() => undefined).then(async () => {
      try {
        await api.setData(`doc/tabs/${tab.id}.json`, tab);
        setSaveState('saved');
      } catch (saveError) {
        setSaveState('error');
        throw saveError;
      }
    });
    tabSaveQueue.current = task.catch(() => undefined);
    return task;
  }, [api]);

  const queueMetaSave = useCallback((next: DocMeta) => {
    setSaveState('saving');
    const task = metaSaveQueue.current.catch(() => undefined).then(async () => {
      try {
        await api.setData('doc/doc.json', next);
        setSaveState('saved');
      } catch (saveError) {
        setSaveState('error');
        throw saveError;
      }
    });
    metaSaveQueue.current = task.catch(() => undefined);
    return task;
  }, [api]);

  const load = useCallback(async () => {
    setLoading(true);
    setError('');
    try {
      const docMeta = normalizeMeta(await api.getData('doc/doc.json'));
      const entries = await Promise.all(docMeta.tabs.map(async (id) => {
        let tab: DocTab;
        try {
          tab = normalizeTab(await api.getData(`doc/tabs/${id}.json`), id);
        } catch {
          tab = normalizeTab({ id, name: id, content: emptyContent(id) }, id);
        }
        return [id, tab] as const;
      }));
      const nextTabs = Object.fromEntries(entries);
      tabsRef.current = nextTabs;
      metaRef.current = docMeta;
      setTabs(nextTabs);
      setMeta(docMeta);
      setActiveTabId(docMeta.tabs.includes(docMeta.activeTab) ? docMeta.activeTab : docMeta.tabs[0]);
    } catch (loadError) {
      setError(loadError instanceof Error ? loadError.message : 'Unable to load document.');
    } finally {
      setLoading(false);
    }
  }, [api]);

  useEffect(() => { void load(); }, [load]);

  useEffect(() => {
    if (revision === loadedRevision.current || saveState === 'saving') return;
    loadedRevision.current = revision;
    void load();
  }, [load, revision, saveState]);

  const saveContent = useCallback(async (id: string, content: JSONContent) => {
    if (readOnly) return;
    const current = tabsRef.current[id];
    if (!current || JSON.stringify(current.content) === JSON.stringify(content)) return;
    const next = { ...current, content };
    updateTabs({ ...tabsRef.current, [id]: next });
    try {
      await queueTabSave(next);
    } catch (saveError) {
      setError(saveError instanceof Error ? saveError.message : 'Unable to save document.');
    }
  }, [queueTabSave, readOnly, updateTabs]);

  const switchTab = async (id: string) => {
    setActiveTabId(id);
    if (readOnly) return;
    const current = metaRef.current;
    if (!current || current.activeTab === id) return;
    const next = { ...current, activeTab: id };
    updateMeta(next);
    try { await queueMetaSave(next); } catch (saveError) { setError(saveError instanceof Error ? saveError.message : 'Unable to switch tabs.'); }
  };

  const addTab = async () => {
    if (readOnly) return;
    const current = metaRef.current;
    if (!current) return;
    const base = `tab-${Date.now().toString(36)}`;
    const id = tabsRef.current[base] ? `${base}-2` : base;
    const tab: DocTab = { version: 1, id, name: `Tab ${current.tabs.length + 1}`, content: emptyContent(`Tab ${current.tabs.length + 1}`) };
    updateTabs({ ...tabsRef.current, [id]: tab });
    const nextMeta = { ...current, tabs: [...current.tabs, id], activeTab: id };
    updateMeta(nextMeta);
    setActiveTabId(id);
    try {
      await queueTabSave(tab);
      await queueMetaSave(nextMeta);
    } catch (saveError) {
      setError(saveError instanceof Error ? saveError.message : 'Unable to add tab.');
    }
  };

  const renameCurrentTab = async () => {
    if (readOnly || !renameTab) return;
    const current = tabsRef.current[renameTab.id];
    if (!current || !renameTab.name.trim()) return;
    const next = { ...current, name: renameTab.name.trim() };
    updateTabs({ ...tabsRef.current, [current.id]: next });
    setRenameTab(null);
    try { await queueTabSave(next); } catch (saveError) { setError(saveError instanceof Error ? saveError.message : 'Unable to rename tab.'); }
  };

  const deleteTab = async (id: string) => {
    if (readOnly) return;
    const current = metaRef.current;
    const tab = tabsRef.current[id];
    if (!current || !tab) return;
    if (current.tabs.length === 1 || !window.confirm(`Delete tab “${tab.name}”?`)) return;
    const nextIds = current.tabs.filter((tabId) => tabId !== id);
    const nextTabs = { ...tabsRef.current };
    delete nextTabs[id];
    const nextMeta = { ...current, tabs: nextIds, activeTab: current.activeTab === id ? nextIds[0] : current.activeTab };
    updateTabs(nextTabs);
    updateMeta(nextMeta);
    if (nextMeta.activeTab !== activeTabId) setActiveTabId(nextMeta.activeTab);
    try {
      await api.deleteData(`doc/tabs/${id}.json`);
      await queueMetaSave(nextMeta);
    } catch (saveError) {
      setError(saveError instanceof Error ? saveError.message : 'Unable to delete tab.');
    }
  };

  const addSuggestion = async (originalText: string, suggestedText: string, range?: { from: number; to: number }) => {
    const tab = tabsRef.current[activeTabId];
    if (!tab || !originalText || !suggestedText) return;
    const suggestion: Suggestion = {
      id: uniqueId(),
      author: artifact.agentName ?? 'You',
      originalText,
      suggestedText,
      status: 'pending',
      ...(range ?? {}),
    };
    const next = { ...tab, suggestions: [...(tab.suggestions ?? []), suggestion] };
    updateTabs({ ...tabsRef.current, [tab.id]: next });
    try { await queueTabSave(next); } catch (saveError) { setError(saveError instanceof Error ? saveError.message : 'Unable to add suggestion.'); }
  };

  const resolveSuggestion = async (id: string, status: 'accepted' | 'rejected') => {
    const tab = tabsRef.current[activeTabId];
    if (!tab) return;
    const next = { ...tab, suggestions: (tab.suggestions ?? []).map((suggestion) => suggestion.id === id ? { ...suggestion, status } : suggestion) };
    updateTabs({ ...tabsRef.current, [tab.id]: next });
    try { await queueTabSave(next); } catch (saveError) { setError(saveError instanceof Error ? saveError.message : 'Unable to update suggestion.'); }
  };

  const activeTab = tabs[activeTabId];
  const tabComments = comments.filter((comment) => comment.anchor?.tabId === activeTabId);

  if (loading && !meta) return <div className="flex h-full items-center justify-center text-sm text-[var(--studio-ink-muted)]">Loading document…</div>;
  if (!meta || !activeTab) return <div className="flex h-full flex-col items-center justify-center gap-3 p-8 text-center"><p className="text-sm text-[var(--studio-ink-muted)]">{error || 'Document contains no tabs.'}</p><button type="button" className={buttonClass} onClick={() => void load()}>Retry</button></div>;

  return (
    <section className="relative flex h-full min-h-0 w-full flex-col bg-[var(--studio-bg)] text-[var(--studio-ink)]" aria-label={`${artifact.title} document editor`}>
      <style>{documentEditorCSS}</style>
      <header className="flex flex-wrap items-center gap-2 border-b border-[var(--studio-border)] bg-[var(--studio-surface)] px-3 py-2">
        <div className="mr-2 min-w-0"><p className="truncate text-sm font-semibold">{meta.name || artifact.title}</p><p className="text-[11px] text-[var(--studio-ink-muted)]">{meta.tabs.length} tab{meta.tabs.length === 1 ? '' : 's'} · Rich text</p></div>
        {!readOnly ? (
          <>
            <div className="flex items-center gap-1.5">
              {(['md', 'docx', 'pdf', 'html'] as const).map((format) => <button type="button" key={format} className={buttonClass} onClick={() => onOpenExport(format)}><Download className="h-3.5 w-3.5" />{format.toUpperCase()}</button>)}
            </div>
            <span className="ml-auto inline-flex items-center gap-1 text-[11px] text-[var(--studio-ink-muted)]" role="status">{saveState === 'saving' ? 'Saving…' : saveState === 'error' ? 'Save failed' : <><CheckCircle2 className="h-3 w-3" />All changes saved</>}</span>
          </>
        ) : null}
      </header>
      {error && <div className="border-b border-red-500/30 bg-red-500/10 px-3 py-2 text-xs text-red-300">{error}</div>}

      <div className="flex min-h-0 flex-1">
        <aside className="flex w-44 shrink-0 flex-col border-r border-[var(--studio-border)] bg-[var(--studio-surface)]" aria-label="Document tabs">
          <div className="flex items-center justify-between border-b border-[var(--studio-border)] px-2 py-2"><span className="text-[11px] font-semibold uppercase tracking-wide text-[var(--studio-ink-muted)]">Tabs</span>{!readOnly ? <button type="button" className={iconButtonClass + ' h-6 w-6'} aria-label="Add document tab" onClick={() => void addTab()}><Plus className="h-3.5 w-3.5" /></button> : null}</div>
          <div className="min-h-0 flex-1 space-y-1 overflow-auto p-2">
            {meta.tabs.map((id) => {
              const tab = tabs[id];
              const count = comments.filter((comment) => comment.anchor?.tabId === id).length;
              return <div key={id} className={`group flex items-center gap-1 rounded-md ${id === activeTabId ? 'bg-[var(--studio-surface-2)]' : 'hover:bg-[var(--studio-surface-2)]'}`}>
                <button type="button" className="flex min-w-0 flex-1 items-center gap-2 px-2 py-2 text-left text-xs" onClick={() => void switchTab(id)}><span className={`h-1.5 w-1.5 shrink-0 rounded-full ${id === activeTabId ? 'bg-[var(--studio-accent)]' : 'bg-transparent'}`} /><span className="truncate">{tab?.name ?? id}</span>{count > 0 && <span className="ml-auto rounded-full bg-[var(--studio-accent)] px-1.5 text-[10px] text-white">{count}</span>}</button>
                {!readOnly ? (
                  <>
                    <button type="button" className="hidden h-6 w-6 items-center justify-center rounded text-[var(--studio-ink-muted)] hover:text-[var(--studio-ink)] group-hover:flex" aria-label={`Rename ${tab?.name ?? id}`} onClick={() => setRenameTab({ id, name: tab?.name ?? id })}><Pencil className="h-3 w-3" /></button>
                    <button type="button" className="hidden h-6 w-6 items-center justify-center rounded text-[var(--studio-ink-muted)] hover:text-red-400 group-hover:flex" aria-label={`Delete ${tab?.name ?? id}`} onClick={() => void deleteTab(id)}><Trash2 className="h-3 w-3" /></button>
                  </>
                ) : null}
              </div>;
            })}
          </div>
        </aside>

        <DocCanvas
          key={`${activeTab.id}-${revision}`}
          tab={activeTab}
          api={api}
          comments={tabComments}
          saveState={saveState}
          readOnly={readOnly}
          onSave={saveContent}
          onAddSuggestion={addSuggestion}
          onResolveSuggestion={resolveSuggestion}
          onSelectComment={onSelectComment}
        />
      </div>

      {!readOnly && renameTab && <Modal title="Rename tab" onClose={() => setRenameTab(null)}><input autoFocus className={inputClass} value={renameTab.name} onChange={(event) => setRenameTab({ ...renameTab, name: event.target.value })} onKeyDown={(event) => { if (event.key === 'Enter') void renameCurrentTab(); }} /><div className="mt-3 flex justify-end gap-2"><button type="button" className={buttonClass} onClick={() => setRenameTab(null)}>Cancel</button><button type="button" className={buttonClass + ' border-[var(--studio-accent)] bg-[var(--studio-accent)] text-white'} disabled={!renameTab.name.trim()} onClick={() => void renameCurrentTab()}>Save name</button></div></Modal>}
    </section>
  );
}

function DocCanvas({ tab, api, comments, saveState, readOnly = false, onSave, onAddSuggestion, onResolveSuggestion, onSelectComment }: {
  tab: DocTab;
  api: EditorAPI;
  comments: CommentRecord[];
  saveState: SaveState;
  readOnly?: boolean;
  onSave: (id: string, content: JSONContent) => Promise<void>;
  onAddSuggestion: (originalText: string, suggestedText: string, range?: { from: number; to: number }) => Promise<void>;
  onResolveSuggestion: (id: string, status: 'accepted' | 'rejected') => Promise<void>;
  onSelectComment?: (commentId: string) => void;
}) {
  const [selectionText, setSelectionText] = useState('');
  const [suggestedText, setSuggestedText] = useState('');
  const [showSuggestionForm, setShowSuggestionForm] = useState(false);
  const [showComment, setShowComment] = useState(false);
  const [commentBody, setCommentBody] = useState('');
  const [commentError, setCommentError] = useState('');
  const saveTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const dirtyRef = useRef(false);
  const onSaveRef = useRef(onSave);
  onSaveRef.current = onSave;

  const editor = useEditor({
    extensions: [
      StarterKit.configure({ heading: { levels: [1, 2, 3] } }),
      Highlight,
      Placeholder.configure({ placeholder: 'Start writing, or select text to suggest an edit…' }),
      Table.configure({ resizable: true }),
      TableRow,
      TableCell,
      TableHeader,
    ],
    content: tab.content,
    editable: !readOnly,
    editorProps: {
      attributes: {
        class: 'docs-editor-content min-h-full px-10 py-8 outline-none',
        'aria-label': 'Document content',
      },
    },
    onUpdate: ({ editor: currentEditor }) => {
      if (readOnly) return;
      dirtyRef.current = true;
      if (saveTimer.current) clearTimeout(saveTimer.current);
      saveTimer.current = setTimeout(() => {
        saveTimer.current = null;
        dirtyRef.current = false;
        void onSaveRef.current(tab.id, currentEditor.getJSON());
      }, 500);
    },
    onSelectionUpdate: ({ editor: currentEditor }) => {
      if (readOnly) return;
      const { from, to } = currentEditor.state.selection;
      setSelectionText(from === to ? '' : currentEditor.state.doc.textBetween(from, to, ' '));
    },
  }, [tab.id, readOnly]);

  useEffect(() => {
    if (editor && !editor.isDestroyed && editor.isEditable !== !readOnly) {
      editor.setEditable(!readOnly, false);
    }
  }, [editor, readOnly]);

  useEffect(() => {
    dirtyRef.current = false;
    return () => {
      if (saveTimer.current) {
        clearTimeout(saveTimer.current);
        saveTimer.current = null;
      }
      if (!readOnly && dirtyRef.current && editor && !editor.isDestroyed) {
        dirtyRef.current = false;
        void onSaveRef.current(tab.id, editor.getJSON());
      }
    };
  }, [editor, readOnly, tab.id]);

  const text = editor?.getText() ?? '';
  const words = text.trim() ? text.trim().split(/\s+/).length : 0;
  const characters = text.length;

  const addSuggestion = async () => {
    if (!selectionText.trim() || !suggestedText.trim()) return;
    const range = editor && editor.state.selection.from !== editor.state.selection.to
      ? { from: editor.state.selection.from, to: editor.state.selection.to }
      : undefined;
    await onAddSuggestion(selectionText, suggestedText, range);
    setSuggestedText('');
    setShowSuggestionForm(false);
  };

  const acceptSuggestion = async (suggestion: Suggestion) => {
    if (!editor) return;
    await onResolveSuggestion(suggestion.id, 'accepted');
    const replaced = replaceSuggestionText(
      editor,
      suggestion.originalText,
      suggestion.suggestedText,
      typeof suggestion.from === 'number' && typeof suggestion.to === 'number' ? { from: suggestion.from, to: suggestion.to } : undefined,
    );
    if (!replaced) editor.chain().focus().insertContent({ type: 'text', text: suggestion.suggestedText }).run();
  };

  const addComment = async () => {
    if (!commentBody.trim()) return;
    setCommentError('');
    try {
      await api.addComment(commentBody.trim(), { tabId: tab.id, summary: selectionText });
      setCommentBody('');
      setShowComment(false);
    } catch (error) {
      setCommentError(error instanceof Error ? error.message : 'Unable to add comment.');
    }
  };

  return (
    <div className="flex min-w-0 flex-1">
      <main className="flex min-w-0 flex-1 flex-col">
        {!readOnly ? (
          <div className="flex flex-wrap items-center gap-1 border-b border-[var(--studio-border)] bg-[var(--studio-surface)] px-3 py-1.5" role="toolbar" aria-label="Text formatting">
            <ToolbarButton label="Heading 1" active={editor?.isActive('heading', { level: 1 })} onClick={() => editor?.chain().focus().toggleHeading({ level: 1 }).run()}><Heading1 className="h-4 w-4" /></ToolbarButton>
            <ToolbarButton label="Heading 2" active={editor?.isActive('heading', { level: 2 })} onClick={() => editor?.chain().focus().toggleHeading({ level: 2 }).run()}><Heading2 className="h-4 w-4" /></ToolbarButton>
            <ToolbarButton label="Heading 3" active={editor?.isActive('heading', { level: 3 })} onClick={() => editor?.chain().focus().toggleHeading({ level: 3 }).run()}><Heading3 className="h-4 w-4" /></ToolbarButton>
            <span className="mx-1 h-5 w-px bg-[var(--studio-border)]" />
            <ToolbarButton label="Bold" active={editor?.isActive('bold')} onClick={() => editor?.chain().focus().toggleBold().run()}><Bold className="h-4 w-4" /></ToolbarButton>
            <ToolbarButton label="Italic" active={editor?.isActive('italic')} onClick={() => editor?.chain().focus().toggleItalic().run()}><Italic className="h-4 w-4" /></ToolbarButton>
            <ToolbarButton label="Inline code" active={editor?.isActive('code')} onClick={() => editor?.chain().focus().toggleCode().run()}><Code className="h-4 w-4" /></ToolbarButton>
            <ToolbarButton label="Bullet list" active={editor?.isActive('bulletList')} onClick={() => editor?.chain().focus().toggleBulletList().run()}><List className="h-4 w-4" /></ToolbarButton>
            <ToolbarButton label="Ordered list" active={editor?.isActive('orderedList')} onClick={() => editor?.chain().focus().toggleOrderedList().run()}><ListOrdered className="h-4 w-4" /></ToolbarButton>
            <ToolbarButton label="Blockquote" active={editor?.isActive('blockquote')} onClick={() => editor?.chain().focus().toggleBlockquote().run()}><Quote className="h-4 w-4" /></ToolbarButton>
            <ToolbarButton label="Code block" active={editor?.isActive('codeBlock')} onClick={() => editor?.chain().focus().toggleCodeBlock().run()}><Code className="h-4 w-4" /></ToolbarButton>
            <ToolbarButton label="Insert table" onClick={() => editor?.chain().focus().insertTable({ rows: 3, cols: 3, withHeaderRow: true }).run()}><Table2 className="h-4 w-4" /></ToolbarButton>
            <ToolbarButton label="Highlight" active={editor?.isActive('highlight')} onClick={() => editor?.chain().focus().toggleHighlight().run()}><Highlighter className="h-4 w-4" /></ToolbarButton>
            <span className="mx-1 h-5 w-px bg-[var(--studio-border)]" />
            <ToolbarButton label="Undo" onClick={() => editor?.chain().focus().undo().run()}><Undo2 className="h-4 w-4" /></ToolbarButton>
            <ToolbarButton label="Redo" onClick={() => editor?.chain().focus().redo().run()}><Redo2 className="h-4 w-4" /></ToolbarButton>
            <span className="mx-1 h-5 w-px bg-[var(--studio-border)]" />
            <button type="button" className={buttonClass} disabled={!selectionText.trim()} onClick={() => { setSuggestedText(selectionText); setShowSuggestionForm(true); }}><Sparkles className="h-3.5 w-3.5" />Suggest edit</button>
            <button type="button" className={buttonClass} onClick={() => setShowComment(true)}><MessageSquare className="h-3.5 w-3.5" />Comment on selection</button>
            <span className="ml-auto whitespace-nowrap px-1 text-[11px] text-[var(--studio-ink-muted)]">{words} words · {characters} chars · {saveState === 'saving' ? 'Saving…' : saveState === 'error' ? 'Save failed' : 'Saved'}</span>
          </div>
        ) : null}
        <div className="min-h-0 flex-1 overflow-auto bg-[var(--studio-bg)]">
          <article className="mx-auto my-5 min-h-[80%] w-full max-w-4xl rounded-lg border border-[var(--studio-border)] bg-[var(--studio-surface)] shadow-sm">
            <EditorContent editor={editor} />
          </article>
        </div>
      </main>

      {!readOnly ? (
        <aside className="flex w-80 shrink-0 flex-col border-l border-[var(--studio-border)] bg-[var(--studio-surface)]" aria-label="Suggestions and comments">
          <section className="border-b border-[var(--studio-border)] p-3">
            <div className="mb-2 flex items-center gap-2"><Sparkles className="h-4 w-4 text-[var(--studio-ink-muted)]" /><h2 className="text-xs font-semibold uppercase tracking-wide text-[var(--studio-ink-muted)]">Suggested edits</h2><span className="ml-auto rounded-full bg-[var(--studio-surface-2)] px-2 py-0.5 text-[10px]">{(tab.suggestions ?? []).filter((suggestion) => suggestion.status === 'pending').length}</span></div>
            {showSuggestionForm ? <div className="space-y-2"><div><p className="mb-1 text-[11px] text-[var(--studio-ink-muted)]">Original selection</p><p className="max-h-20 overflow-auto rounded-md border border-[var(--studio-border)] bg-[var(--studio-bg)] p-2 text-xs">{selectionText}</p></div><textarea autoFocus className={`${inputClass} h-24 resize-y text-xs`} value={suggestedText} onChange={(event) => setSuggestedText(event.target.value)} aria-label="Suggested replacement" /><div className="flex justify-end gap-2"><button type="button" className={buttonClass} onClick={() => setShowSuggestionForm(false)}>Cancel</button><button type="button" className={buttonClass + ' border-[var(--studio-accent)] bg-[var(--studio-accent)] text-white'} disabled={!suggestedText.trim() || suggestedText === selectionText} onClick={() => void addSuggestion()}>Add suggestion</button></div></div> : <button type="button" className={buttonClass + ' w-full justify-center'} disabled={!selectionText.trim()} onClick={() => { setSuggestedText(selectionText); setShowSuggestionForm(true); }}><Plus className="h-3.5 w-3.5" />Suggest from selection</button>}
            <div className="mt-3 space-y-2">
              {(tab.suggestions ?? []).length === 0 && <p className="py-3 text-center text-[11px] text-[var(--studio-ink-muted)]">Select text to propose a revision.</p>}
              {(tab.suggestions ?? []).map((suggestion) => <article key={suggestion.id} className="rounded-md border border-[var(--studio-border)] bg-[var(--studio-bg)] p-2.5"><div className="mb-1.5 flex items-center gap-2"><span className="truncate text-[11px] font-medium">{suggestion.author}</span><span className={`ml-auto rounded-full px-1.5 py-0.5 text-[10px] ${suggestion.status === 'accepted' ? 'bg-emerald-500/15 text-emerald-400' : suggestion.status === 'rejected' ? 'bg-red-500/15 text-red-400' : 'bg-amber-500/15 text-amber-400'}`}>{suggestion.status}</span></div><p className="whitespace-pre-wrap text-[11px] text-[var(--studio-ink-muted)] line-through">{suggestion.originalText}</p><p className="mt-1 whitespace-pre-wrap text-xs">{suggestion.suggestedText}</p>{suggestion.status === 'pending' && <div className="mt-2 flex gap-2"><button type="button" className={buttonClass + ' flex-1 justify-center'} onClick={() => void acceptSuggestion(suggestion)}><Check className="h-3.5 w-3.5" />Accept</button><button type="button" className={buttonClass + ' flex-1 justify-center'} onClick={() => void onResolveSuggestion(suggestion.id, 'rejected')}><X className="h-3.5 w-3.5" />Reject</button></div>}</article>)}
            </div>
          </section>
          <section className="min-h-0 flex-1 overflow-auto p-3">
            <div className="mb-2 flex items-center gap-2"><MessageSquare className="h-4 w-4 text-[var(--studio-ink-muted)]" /><h2 className="text-xs font-semibold uppercase tracking-wide text-[var(--studio-ink-muted)]">Tab comments</h2><span className="ml-auto rounded-full bg-[var(--studio-surface-2)] px-2 py-0.5 text-[10px]">{comments.length}</span></div>
            {comments.length === 0 ? <p className="py-4 text-center text-[11px] text-[var(--studio-ink-muted)]">No comments on this tab.</p> : <div className="space-y-2">{comments.map((comment) => <button type="button" key={comment.id} className="w-full rounded-md border border-[var(--studio-border)] bg-[var(--studio-bg)] p-2.5 text-left hover:bg-[var(--studio-surface-2)]" onClick={() => onSelectComment?.(comment.id)}><div className="flex items-center gap-2 text-[11px]"><span className="font-medium">{comment.author}</span><span className="ml-auto text-[var(--studio-ink-muted)]">{comment.status}</span></div>{comment.anchor?.summary && <p className="mt-1 truncate text-[11px] italic text-[var(--studio-ink-muted)]">“{comment.anchor.summary}”</p>}<p className="mt-1 whitespace-pre-wrap text-xs">{comment.body}</p></button>)}</div>}
          </section>
        </aside>
      ) : null}

      {!readOnly && showComment && <Modal title="Comment on selection" onClose={() => setShowComment(false)}><p className="mb-2 truncate rounded-md border border-[var(--studio-border)] bg-[var(--studio-bg)] p-2 text-xs italic text-[var(--studio-ink-muted)]">{selectionText || 'Current cursor position'}</p><textarea autoFocus className={`${inputClass} h-28 resize-y`} value={commentBody} onChange={(event) => setCommentBody(event.target.value)} placeholder="Add your comment…" />{commentError && <p className="mt-2 text-xs text-red-400">{commentError}</p>}<div className="mt-3 flex justify-end gap-2"><button type="button" className={buttonClass} onClick={() => setShowComment(false)}>Cancel</button><button type="button" className={buttonClass + ' border-[var(--studio-accent)] bg-[var(--studio-accent)] text-white'} disabled={!commentBody.trim()} onClick={() => void addComment()}>Add comment</button></div></Modal>}
    </div>
  );
}

function ToolbarButton({ label, active, onClick, children }: { label: string; active?: boolean; onClick: () => void; children: ReactNode }) {
  return <button type="button" aria-label={label} title={label} aria-pressed={active} className={`inline-flex h-8 w-8 items-center justify-center rounded-md border focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--studio-accent)] ${active ? 'border-[var(--studio-accent)] bg-[color-mix(in_srgb,var(--studio-accent)_16%,transparent)] text-[var(--studio-accent)]' : 'border-transparent text-[var(--studio-ink-muted)] hover:bg-[var(--studio-surface-2)] hover:text-[var(--studio-ink)]'}`} onClick={onClick}>{children}</button>;
}

function Modal({ title, children, onClose }: { title: string; children: ReactNode; onClose: () => void }) {
  return <div className="absolute inset-0 z-50 flex items-center justify-center bg-black/55 p-4" role="presentation" onMouseDown={(event) => { if (event.target === event.currentTarget) onClose(); }}><section className="w-full max-w-lg rounded-xl border border-[var(--studio-border)] bg-[var(--studio-surface)] p-4 shadow-2xl" role="dialog" aria-modal="true" aria-label={title}><header className="mb-3 flex items-center justify-between"><h2 className="text-sm font-semibold">{title}</h2><button type="button" className={iconButtonClass} aria-label="Close dialog" onClick={onClose}><X className="h-4 w-4" /></button></header>{children}</section></div>;
}

const documentEditorCSS = `
.docs-editor-content{color:var(--studio-ink);font:15px/1.75 ui-sans-serif,system-ui,-apple-system,"Segoe UI",sans-serif;caret-color:var(--studio-accent)}
.docs-editor-content>*+*{margin-top:.85em}
.docs-editor-content h1{font-size:2.15rem;line-height:1.2;font-weight:700;letter-spacing:-.025em;margin-top:0}
.docs-editor-content h2{font-size:1.55rem;line-height:1.3;font-weight:650;margin-top:1.5em}
.docs-editor-content h3{font-size:1.2rem;line-height:1.35;font-weight:650;margin-top:1.3em}
.docs-editor-content p.is-editor-empty:first-child::before{content:attr(data-placeholder);float:left;height:0;pointer-events:none;color:var(--studio-ink-muted)}
.docs-editor-content ul{list-style:disc;padding-left:1.5em}.docs-editor-content ol{list-style:decimal;padding-left:1.5em}.docs-editor-content li>p{margin:0}.docs-editor-content li+li{margin-top:.25em}
.docs-editor-content blockquote{border-left:3px solid var(--studio-accent);padding:.15em 1em;color:var(--studio-ink-muted);background:var(--studio-surface-2);border-radius:0 .375rem .375rem 0}
.docs-editor-content code{font-family:ui-monospace,SFMono-Regular,Menlo,monospace;font-size:.88em;background:var(--studio-surface-2);border:1px solid var(--studio-border);border-radius:.25rem;padding:.1em .3em}
.docs-editor-content pre{background:var(--studio-bg);border:1px solid var(--studio-border);border-radius:.5rem;padding:1em;overflow:auto}.docs-editor-content pre code{background:transparent;border:0;padding:0}
.docs-editor-content mark{background:rgba(250,204,21,.35);color:inherit;border-radius:.15rem;padding:.05em .15em}
.docs-editor-content table{width:100%;border-collapse:collapse;table-layout:fixed;overflow:hidden}.docs-editor-content table td,.docs-editor-content table th{border:1px solid var(--studio-border);padding:.5em .65em;vertical-align:top;position:relative}.docs-editor-content table th{background:var(--studio-surface-2);font-weight:600;text-align:left}.docs-editor-content table .selectedCell::after{content:"";position:absolute;inset:0;background:rgba(59,130,246,.12);pointer-events:none}.docs-editor-content hr{border:0;border-top:1px solid var(--studio-border)}
.docs-editor-content a{color:var(--studio-accent);text-decoration:underline}
`;
