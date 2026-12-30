import {
  closeSearchPanel,
  findNext,
  findPrevious,
  getSearchQuery,
  openSearchPanel,
  replaceAll,
  replaceNext,
  search,
  searchKeymap,
  SearchQuery,
  setSearchQuery,
} from "@codemirror/search";
import { Compartment, EditorSelection, EditorState } from "@codemirror/state";
import { EditorView, keymap, type Panel } from "@codemirror/view";

const MATCH_COUNT_LIMIT = 10_000;

interface FindSnapshot {
  panel: HTMLElement;
  query: string;
  replacement: string;
  current: number;
  total: number;
  limited: boolean;
  readOnly: boolean;
}

export class SourceFindModel {
  private readonly phrases = new Compartment();
  private view: EditorView | null = null;
  private snapshot: FindSnapshot | null = null;
  private listeners = new Set<() => void>();
  private matches: { from: number; to: number }[] = [];
  private limited = false;

  readonly extension = [
    this.phrases.of([]),
    search({ literal: true, top: true, createPanel: (view) => this.createPanel(view) }),
    // Find has its own shortcut routing. Go to Line and selection commands
    // continue to use CodeMirror's editor keymap.
    keymap.of(
      searchKeymap.filter(
        ({ key }) => key === "Mod-Alt-g" || key === "Mod-d" || key === "Mod-Shift-l",
      ),
    ),
  ];

  readonly subscribe = (listener: () => void) => {
    this.listeners.add(listener);
    return () => {
      this.listeners.delete(listener);
    };
  };

  readonly getSnapshot = () => this.snapshot;

  open(view: EditorView, seedSelection: boolean) {
    const previous = getSearchQuery(view.state);
    const { from, to } = view.state.selection.main;
    const singleLine = view.state.doc.lineAt(from).number === view.state.doc.lineAt(to).number;
    const query =
      seedSelection && singleLine && from !== to ? view.state.sliceDoc(from, to) : previous.search;
    openSearchPanel(view);
    // CodeMirror seeds on open too, but its default accepts multiline text,
    // imposes a length limit and resets replacement when reseeding.
    this.setQuery(query, previous.replace);
  }

  setPhrases(phrases: Record<string, string>) {
    const view = this.view;
    if (!view) return;
    // Updating phrases redraws CodeMirror's panels, including Find.
    if (Object.entries(phrases).every(([key, text]) => view.state.phrase(key) === text)) return;
    view.dispatch({ effects: this.phrases.reconfigure(EditorState.phrases.of(phrases)) });
  }

  close() {
    const view = this.view;
    if (!view) return;
    closeSearchPanel(view);
    view.focus();
  }

  navigate(backward: boolean) {
    if (this.view && this.snapshot?.total) (backward ? findPrevious : findNext)(this.view);
  }

  replace(all: boolean) {
    if (this.view && !this.view.state.readOnly && this.snapshot?.total) {
      (all ? replaceAll : replaceNext)(this.view);
    }
  }

  setSearch(query: string) {
    const view = this.view;
    if (!view) return;
    this.setQuery(query, getSearchQuery(view.state).replace);
    if (!this.matches.length) return;
    const start = view.state.selection.main.from;
    const cursor = getSearchQuery(view.state).getCursor(view.state, start);
    const match = cursor.next();
    const { from, to } = match.done ? this.matches[0] : match.value;
    const selection = EditorSelection.range(from, to);
    view.dispatch({
      selection: EditorSelection.create([selection]),
      effects: EditorView.scrollIntoView(selection),
      userEvent: "select.search",
    });
  }

  setReplacement(replacement: string) {
    if (this.view) this.setQuery(getSearchQuery(this.view.state).search, replacement);
  }

  private setQuery(query: string, replacement: string) {
    this.view?.dispatch({
      effects: setSearchQuery.of(
        new SearchQuery({ search: query, replace: replacement, literal: true }),
      ),
    });
  }

  private createPanel(view: EditorView): Panel {
    const dom = document.createElement("div");
    return {
      dom,
      top: true,
      mount: () => {
        this.view = view;
        this.update(view, dom, true);
      },
      update: ({ docChanged, selectionSet, state, startState }) => {
        const query = getSearchQuery(state);
        const previous = getSearchQuery(startState);
        const recount = docChanged || query.search !== previous.search;
        if (
          recount ||
          selectionSet ||
          query.replace !== previous.replace ||
          state.readOnly !== startState.readOnly
        ) {
          this.update(view, dom, recount);
        }
      },
      destroy: () => {
        this.view = null;
        this.matches = [];
        this.publish(null);
      },
    };
  }

  private update(view: EditorView, panel: HTMLElement, recount: boolean) {
    const query = getSearchQuery(view.state);
    if (recount) {
      this.matches = [];
      this.limited = false;
      if (query.valid) {
        const cursor = query.getCursor(view.state);
        for (let match = cursor.next(); !match.done; match = cursor.next()) {
          if (this.matches.length === MATCH_COUNT_LIMIT) {
            this.limited = true;
            break;
          }
          this.matches.push(match.value);
        }
      }
    }
    const { from, to } = view.state.selection.main;
    this.publish({
      panel,
      query: query.search,
      replacement: query.replace,
      current: this.matches.findIndex((match) => match.from === from && match.to === to) + 1,
      total: this.matches.length,
      limited: this.limited,
      readOnly: view.state.readOnly,
    });
  }

  private publish(snapshot: FindSnapshot | null) {
    this.snapshot = snapshot;
    for (const listener of this.listeners) listener();
  }
}
