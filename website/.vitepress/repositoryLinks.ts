import type MarkdownIt from "markdown-it";

/**
 * 有几页的正文就是仓库 docs/ 里的文件（用 @include 引进来，只维护一份）。
 * 那些文件之间用文件名互相链接，在站点里要换成对应的页面；站点没有收的，指到 GitHub。
 */
const PAGES: Record<string, string> = {
  "production-checklist.md": "/en/deploy/production-checklist",
  "production-checklist_CN.md": "/deploy/production-checklist",
  "multi-instance-deployment.md": "/en/deploy/multi-instance",
  "multi-instance-deployment_CN.md": "/deploy/multi-instance",
  "postgres-redis-migration.md": "/en/deploy/postgres-redis",
  "reverse-proxy_CN.md": "/deploy/reverse-proxy",
  "codex-model-catalog_CN.md": "/reference/codex-model-catalog",
  "sdk-usage.md": "/en/reference/sdk-usage",
  "sdk-usage_CN.md": "/reference/sdk-usage",
  "sdk-advanced.md": "/en/reference/sdk-advanced",
  "sdk-advanced_CN.md": "/reference/sdk-advanced",
  "sdk-access.md": "/en/reference/sdk-access",
  "sdk-access_CN.md": "/reference/sdk-access",
  "sdk-watcher.md": "/en/reference/sdk-watcher",
  "sdk-watcher_CN.md": "/reference/sdk-watcher",
};

const REPOSITORY_FILE = /^(?:\.\/|\.\.\/docs\/)?([\w-]+\.md)(#.*)?$/;

export function repositoryLinks(md: MarkdownIt, repository: string): void {
  md.core.ruler.push("clirelay-repository-links", (state) => {
    // 只处理引进来的页面：自己写的页面里，断链要让构建失败。
    if (!state.env.frontmatter?.repositoryFile) return;
    for (const block of state.tokens) {
      for (const token of block.children ?? []) {
        if (token.type !== "link_open") continue;
        const match = REPOSITORY_FILE.exec(token.attrGet("href") ?? "");
        if (!match) continue;
        const [, file, hash = ""] = match;
        const page = PAGES[file];
        token.attrSet("href", page ? `${page}${hash}` : `${repository}/blob/main/docs/${file}${hash}`);
      }
    }
  });
}
