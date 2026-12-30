import { Component, memo, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { RetainedPanel } from "@/widgets/retained-panel";
import { FileHtmlPreview } from "./html-preview";
import { FileMarkdownPreview } from "./markdown-preview";
import { filePreviewRenderKind, type DocumentChoice } from "./render-mode";

interface ViewProps {
  active: boolean;
  children: ReactNode;
}

// Keep CodeMirror and the rendered DOM in place. In particular, typing in
// Source must never feed partial markup to a previously visited iframe.
const ViewContent = memo(
  function ViewContent({ children }: ViewProps) {
    return children;
  },
  (_, next) => !next.active,
);

function DocumentView({ active, children }: ViewProps) {
  const [visited, setVisited] = useState(active);
  const ref = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    if (active) {
      setVisited(true);
      return;
    }
    const selection = window.getSelection();
    if (selection?.anchorNode && ref.current?.contains(selection.anchorNode))
      selection.removeAllRanges();
  }, [active]);
  if (!active && !visited) return null;
  return (
    <RetainedPanel active={active}>
      <div ref={ref} className="flex min-h-0 flex-1 flex-col">
        <ViewContent active={active}>{children}</ViewContent>
      </div>
    </RetainedPanel>
  );
}

class PreviewBoundary extends Component<
  { children: ReactNode; fallback: string; content: string },
  { failed: boolean }
> {
  state = { failed: false };
  static getDerivedStateFromError() {
    return { failed: true };
  }
  componentDidUpdate(previous: Readonly<{ content: string }>) {
    if (this.state.failed && previous.content !== this.props.content)
      this.setState({ failed: false });
  }
  render() {
    return this.state.failed ? (
      <div role="alert" className="p-4 text-sm text-destructive">
        {this.props.fallback}
      </div>
    ) : (
      this.props.children
    );
  }
}

export function DocumentViews({
  mode,
  path,
  content,
  children,
}: {
  mode?: DocumentChoice["mode"];
  path: string;
  content: string;
  children: ReactNode;
}) {
  const { t } = useTranslation();
  const kind = mode && filePreviewRenderKind(path);
  if (!kind) return children;
  return (
    <>
      <DocumentView active={mode === "source"}>{children}</DocumentView>
      <DocumentView active={mode === "preview"}>
        <PreviewBoundary content={content} fallback={t("panels.file.failedToLoadPreview")}>
          {kind === "html" ? (
            <FileHtmlPreview html={content} testID="file-html-preview" />
          ) : (
            <div className="min-h-0 flex-1 overflow-y-auto" data-testid="file-markdown-preview">
              <FileMarkdownPreview source={content} />
            </div>
          )}
        </PreviewBoundary>
      </DocumentView>
    </>
  );
}
