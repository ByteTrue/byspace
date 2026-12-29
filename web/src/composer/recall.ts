import type { SessionState } from "@/stores/session-store";
import type { ComposerKeyPressEvent } from "./input/input";

type History = Pick<SessionState, "agentStreamHead" | "agentStreamTail">;

export function sentPrompts(session: History | undefined, agentId: string): string[] {
  if (!session) return [];
  const messages: string[] = [];
  for (const stream of [session.agentStreamHead, session.agentStreamTail]) {
    const items = stream.get(agentId);
    if (!items) continue;
    for (let i = items.length - 1; i >= 0; i--) {
      const item = items[i];
      if (item.kind !== "user_message") continue;
      if (!item.text.trim()) continue;
      if (messages.at(-1) !== item.text) messages.push(item.text);
    }
  }
  return messages;
}

type RecallKey = Pick<ComposerKeyPressEvent, "key" | "hasModifier" | "input">;

interface RecalledPrompt {
  text: string;
  index: number;
}

export class ComposerRecall {
  private current: RecalledPrompt | null = null;
  private readonly read: () => readonly string[];

  constructor(read: () => readonly string[]) {
    this.read = read;
  }

  showing(text: string): boolean {
    return this.current?.text === text;
  }

  edited(text: string) {
    if (!this.showing(text)) this.current = null;
  }

  move({ key, hasModifier, input }: RecallKey): string | null {
    if (hasModifier) return null;
    const up = key === "ArrowUp";
    const isVerticalArrow = up || key === "ArrowDown";
    if (!isVerticalArrow) return null;
    const { text, selection } = input;
    if (selection.start !== selection.end) return null;
    this.edited(text);
    const startsRecall = up && text === "";
    const browsing = this.current !== null || startsRecall;
    if (!browsing) return null;
    // Leave movement between lines to the textarea.
    const canMoveUp = up && text.slice(0, selection.start).includes("\n");
    const canMoveDown = !up && text.includes("\n", selection.end);
    const movesBetweenLines = canMoveUp || canMoveDown;
    if (movesBetweenLines) return null;
    const index = (this.current?.index ?? -1) + (up ? 1 : -1);
    if (index < 0) {
      this.current = null;
      return "";
    }
    const next = this.read()[index];
    if (next === undefined) return null;
    this.current = { text: next, index };
    return next;
  }
}
