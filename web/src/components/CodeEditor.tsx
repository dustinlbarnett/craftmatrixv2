import { defaultKeymap, history, historyKeymap } from "@codemirror/commands";
import { bracketMatching, HighlightStyle, indentOnInput, StreamLanguage, syntaxHighlighting, type StreamParser } from "@codemirror/language";
import { javascript, json } from "@codemirror/legacy-modes/mode/javascript";
import { lua } from "@codemirror/legacy-modes/mode/lua";
import { properties } from "@codemirror/legacy-modes/mode/properties";
import { shell } from "@codemirror/legacy-modes/mode/shell";
import { toml } from "@codemirror/legacy-modes/mode/toml";
import { xml } from "@codemirror/legacy-modes/mode/xml";
import { yaml } from "@codemirror/legacy-modes/mode/yaml";
import { highlightSelectionMatches, search, searchKeymap } from "@codemirror/search";
import { EditorState } from "@codemirror/state";
import { EditorView, highlightActiveLine, highlightSpecialChars, keymap, lineNumbers } from "@codemirror/view";
import { tags } from "@lezer/highlight";
import { useEffect, useEffectEvent, useRef } from "react";
import css from "./Editors.module.css";

const languages: Record<string, StreamParser<unknown>> = {
  yml: yaml, yaml, json, mcmeta: json, json5: javascript, js: javascript, properties, conf: properties, cfg: properties, ini: properties, env: properties, toml, sh: shell, xml, html: xml, lua,
};

const colors = HighlightStyle.define([
  { tag: [tags.propertyName, tags.atom, tags.definition(tags.variableName), tags.tagName, tags.typeName], color: "var(--color-accent)" },
  { tag: [tags.string, tags.attributeValue], color: "var(--color-good)" },
  { tag: [tags.number, tags.bool, tags.keyword, tags.attributeName, tags.heading], color: "var(--color-warn)" },
  { tag: [tags.comment, tags.meta], color: "var(--color-text-muted)" },
  { tag: tags.invalid, color: "var(--color-bad)" },
]);

const look = EditorView.theme({
  "&": { height: "100%", backgroundColor: "var(--color-surface-sunken)", color: "var(--color-text)", fontSize: "inherit" },
  "&.cm-focused": { outline: "none" },
  ".cm-scroller": { fontFamily: "var(--font-mono)", lineHeight: "1.6" },
  ".cm-content": { caretColor: "var(--color-text)", padding: "var(--space-3) 0" },
  ".cm-gutters": { backgroundColor: "var(--color-surface-sunken)", color: "var(--color-text-muted)", borderRight: "var(--border-width) solid var(--color-border)" },
  ".cm-activeLine, .cm-activeLineGutter": { backgroundColor: "var(--color-surface-hover)" },
  ".cm-panels": { backgroundColor: "var(--color-surface)", color: "var(--color-text)" },
  ".cm-panels.cm-panels-top": { borderBottom: "var(--border-width) solid var(--color-border)" },
  ".cm-textfield, .cm-button": { fontSize: "inherit", background: "var(--color-surface)", border: "var(--border-width) solid var(--color-border-strong)", borderRadius: "var(--radius-small)", color: "var(--color-text)" },
  ".cm-searchMatch, .cm-selectionMatch": { backgroundColor: "var(--color-warn-soft)" },
  ".cm-searchMatch-selected": { backgroundColor: "var(--color-accent-soft)", outline: "var(--border-width) solid var(--color-accent)" },
  ".cm-matchingBracket, &.cm-focused .cm-matchingBracket": { backgroundColor: "var(--color-accent-soft)", color: "inherit" },
});

// The editor counts every line end as one character. Files from Windows get theirs back.
const plain = (text: string) => text.replace(/\r\n?/g, "\n");

type Props = {
  label: string;
  /** Its ending decides the colors. */
  fileName?: string;
  value: string;
  onChange?: (value: string) => void;
  readOnly?: boolean;
};

export default function CodeEditor({ label, fileName = "", value, onChange, readOnly = false }: Props) {
  const place = useRef<HTMLDivElement>(null);
  const view = useRef<EditorView>(null);
  const windows = useRef(false);
  const changed = useEffectEvent((text: string) => onChange?.(windows.current ? text.replaceAll("\n", "\r\n") : text));
  const firstText = useEffectEvent(() => value);

  useEffect(() => {
    const language = languages[fileName.slice(fileName.lastIndexOf(".") + 1).toLowerCase()];
    const text = firstText();
    windows.current = text.includes("\r\n");
    const editor = new EditorView({
      parent: place.current!,
      state: EditorState.create({
        doc: plain(text),
        extensions: [
          lineNumbers(), highlightSpecialChars(), history(), indentOnInput(), bracketMatching(), highlightActiveLine(), highlightSelectionMatches(), search({ top: true }),
          keymap.of([...defaultKeymap, ...historyKeymap, ...searchKeymap]),
          language ? StreamLanguage.define(language) : [], syntaxHighlighting(colors), look,
          EditorState.readOnly.of(readOnly),
          EditorView.contentAttributes.of({ "aria-label": label, spellcheck: "false", ...(readOnly && { "aria-readonly": "true" }) }),
          EditorView.updateListener.of((u) => {
            if (u.docChanged && !u.transactions.some((t) => t.isUserEvent("sync"))) changed(u.state.doc.toString());
          }),
        ],
      }),
    });
    view.current = editor;
    return () => editor.destroy();
  }, [label, fileName, readOnly]);

  // The text can also change from outside, such as after a reload of the file.
  useEffect(() => {
    const editor = view.current;
    if (!editor || editor.state.doc.toString() === plain(value)) return;
    windows.current = value.includes("\r\n");
    editor.dispatch({ changes: { from: 0, to: editor.state.doc.length, insert: plain(value) }, userEvent: "sync" });
  }, [value]);

  return <div ref={place} className={css.code} />;
}
