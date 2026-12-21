import { describe, expect, it } from "vitest";
import { createAssistantMarkdownParser, parseAssistantMarkdownBlock } from "./markdown-parser";

describe("assistant image rows", () => {
  const parser = createAssistantMarkdownParser();

  it("groups across breaks and spaces without moving surrounding prose into one paragraph", () => {
    const blocks = parseAssistantMarkdownBlock(
      "Intro ![one](a.png)  \n![two](b.png) ![three](c.png)\n\n![four](d.png) Caption",
      parser,
    );
    expect(blocks).toHaveLength(2);
    expect(blocks[0].children[0].content).toBe("Intro ");
    const row = blocks[0].children[1];
    expect(row.type).toBe("image_row");
    expect(row.children.map((image) => image.attributes.alt)).toEqual([
      "one",
      "two",
      "three",
      "four",
    ]);
    expect(blocks[1].children[0].content).toBe(" Caption");
  });

  it("groups within quotes and list items, but not across list items or code", () => {
    const [quote, list, code] = parseAssistantMarkdownBlock(
      "> ![one](a.png)\n> ![two](b.png)\n\n- ![one](a.png) ![two](b.png)\n- ![three](c.png)\n\n`![four](d.png)`",
      parser,
    );
    expect(quote.children[0].children[0].children).toHaveLength(2);
    expect(list.children[0].children[0].children).toHaveLength(2);
    expect(list.children[1].children[0].children).toHaveLength(1);
    expect(code.children[0].type).toBe("code_inline");
  });
});

describe("createAssistantMarkdownParser", () => {
  it("renders agent text verbatim", () => {
    const parser = createAssistantMarkdownParser();

    // The reported bug, plus the substitutions that share its cause.
    expect(parser.renderInline("(c) (C) (r) (tm) (p)")).toBe("(c) (C) (r) (tm) (p)");
    expect(parser.renderInline("wait for it...")).toBe("wait for it...");
    expect(parser.renderInline("a -- b")).toBe("a -- b");
    // Smart quotes are off too: a curled quote is not pasteable into a shell.
    expect(parser.renderInline(`run --name="my repo"`)).toBe("run --name=&quot;my repo&quot;");
    expect(parser.renderInline("it's fine")).toBe("it's fine");
  });

  it("allows file:// links, unlike every other parser", () => {
    const parser = createAssistantMarkdownParser();

    expect(parser.render("[open](file:///tmp/a.ts)")).toContain('href="file:///tmp/a.ts"');
  });

  it("still rejects javascript: links", () => {
    const parser = createAssistantMarkdownParser();

    expect(parser.render("[x](javascript:alert(1))")).not.toContain("href");
  });
});
