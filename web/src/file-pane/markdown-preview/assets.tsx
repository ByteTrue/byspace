import { createContext, useCallback, type ReactNode, useContext, useMemo, useState } from "react";
import { Button } from "@/ui/button";
import { useAttachmentPreviewUrl } from "@/attachments/use-attachment-preview-url";
import { useAppActivelyVisible } from "@/hooks/use-app-visible";
import { createSharedMarkdownRules } from "@/markdown/renderer";
import type { MarkdownRules, MarkdownRule } from "@/markdown/render";
import {
  useHostRuntimeConnection,
  useHostRuntimeConnectionEpoch,
  useHostRuntimeIsConnected,
} from "@/runtime/host-runtime";
import { useRetainedPanelActive } from "@/widgets/retained-panel";
import type { WorkspaceFileOpenRequest, WorkspaceFileLocation } from "@/workspace/file-open";
import type { WorkspaceGitClient } from "@/daemon/daemon-connection";
import type { AttachmentMetadata } from "@/types/attachment";
import { useLiveFile } from "../live-file/hook";
import { useFilePreview } from "../preview-lifecycle/hook";
import { documentReference } from "./reference";

interface Origin {
  serverId: string;
  cwd: string;
  path: string;
  open: (request: WorkspaceFileOpenRequest) => void;
}

export const MarkdownOrigin = createContext<Origin | null>(null);

function AttachmentImage({ attachment, alt }: { attachment: AttachmentMetadata; alt: string }) {
  const url = useAttachmentPreviewUrl(attachment);
  const [failed, setFailed] = useState(false);
  const onError = useCallback(() => setFailed(true), []);
  if (!url || failed) return <span>{alt}</span>;
  return <img className="md-image" src={url} alt={alt} onError={onError} />;
}

interface ImageTarget {
  serverId: string;
  cwd: string;
  path: string;
  alt: string;
}

function LiveImage({
  serverId,
  cwd,
  path,
  alt,
  connection,
}: ImageTarget & { connection: WorkspaceGitClient }) {
  const live = useLiveFile({ serverId, connection, cwd, path, enabled: true, liveUpdates: true });
  const lifecycle = useFilePreview({
    serverId,
    targetKey: `${cwd}:${path}`,
    liveFileSnapshot: live.snapshot,
  });
  if (
    live.snapshot.read.status !== "idle" ||
    live.file?.kind !== "image" ||
    !live.file.imageDigest ||
    lifecycle.status !== "ready" ||
    lifecycle.preview.file.revision !== live.file.revision
  )
    return <span>{alt}</span>;
  const attachment = lifecycle.preview.imageAttachment;
  return attachment ? (
    <AttachmentImage key={attachment.id} attachment={attachment} alt={alt} />
  ) : (
    <span>{alt}</span>
  );
}

function LocalImage(target: ImageTarget) {
  const active = useRetainedPanelActive();
  const visible = useAppActivelyVisible();
  const connection = useHostRuntimeConnection(target.serverId)?.workspaceGit;
  const connected = useHostRuntimeIsConnected(target.serverId);
  const epoch = useHostRuntimeConnectionEpoch(target.serverId);
  if (!active || !visible || !connected || !connection) return <span>{target.alt}</span>;
  return <LiveImage key={epoch} {...target} connection={connection} />;
}

function FileLink({
  open,
  location,
  children,
}: {
  open: Origin["open"];
  location: WorkspaceFileLocation;
  children: ReactNode;
}) {
  const onClick = useCallback(() => open({ location, disposition: "main" }), [location, open]);
  return (
    <Button
      variant="link"
      type="button"
      className="h-auto cursor-pointer p-0 text-left whitespace-normal underline"
      onClick={onClick}
    >
      {children}
    </Button>
  );
}

const shared = createSharedMarkdownRules();

export function useDocumentRules(): MarkdownRules {
  const origin = useContext(MarkdownOrigin);
  return useMemo(() => {
    const link: MarkdownRule = (node, children, parents) => {
      const href = node.attributes.href ?? "";
      if (/^(?:https?:\/\/|mailto:)/i.test(href)) return shared.link?.(node, children, parents);
      const location = origin && documentReference(origin, href);
      if (!origin || !location) return <span key={node.key}>{children}</span>;
      return (
        <FileLink key={node.key} open={origin.open} location={location}>
          {children}
        </FileLink>
      );
    };
    const image: MarkdownRule = (node, children, parents) => {
      const src = node.attributes.src ?? "";
      if (/^(?:https?:\/\/|data:image\/)/i.test(src))
        return shared.image?.(node, children, parents);
      const reference = origin && documentReference(origin, src);
      const alt = node.attributes.alt ?? "";
      if (
        !origin ||
        !reference ||
        reference.lineStart ||
        !/[.](png|jpe?g|gif|webp|svg)$/i.test(reference.path)
      )
        return <span key={node.key}>{alt}</span>;
      return (
        <LocalImage
          key={JSON.stringify([node.key, origin.serverId, origin.cwd, reference.path])}
          serverId={origin.serverId}
          cwd={origin.cwd}
          path={reference.path}
          alt={alt}
        />
      );
    };
    return { ...shared, link, blocklink: link, image };
  }, [origin]);
}
