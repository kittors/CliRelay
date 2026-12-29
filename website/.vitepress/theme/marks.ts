import type MarkdownIt from "markdown-it";

/** 正文里的 → 和表格里的 ✓ 换成自己画的图标。源文件里照常打这两个字，写起来方便、在 GitHub 上也读得通。 */
const GLYPHS: Record<string, string> = {
  "→": '<Icon name="next" />',
  "✓": '<Icon name="check" label="✓" />',
};

export function drawnGlyphs(md: MarkdownIt): void {
  md.core.ruler.push("clirelay-drawn-glyphs", (state) => {
    for (const [index, block] of state.tokens.entries()) {
      if (block.type !== "inline" || !block.children) continue;
      // 标题会进目录和锚点，保持纯文字。
      if (state.tokens[index - 1]?.type === "heading_open") continue;
      block.children = block.children.flatMap((token) => {
        if (token.type !== "text" || !/[→✓]/.test(token.content)) return [token];
        return token.content.split(/(\s*[→✓]\s*)/).filter(Boolean).map((piece) => {
          const drawn = GLYPHS[piece.trim()];
          const next = new state.Token(drawn ? "html_inline" : "text", "", 0);
          next.content = drawn ?? piece;
          return next;
        });
      });
    }
  });
}
