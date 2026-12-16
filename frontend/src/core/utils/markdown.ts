import { marked } from 'marked';
import DOMPurify from 'dompurify';
import katex from 'katex';

/**
 * Renders Markdown with LaTeX math safely:
 * 1. LaTeX segments are extracted before Markdown parsing (so `_`, `*`, `\\` survive).
 * 2. Markdown HTML is sanitized with DOMPurify.
 * 3. KaTeX output replaces placeholders after sanitization.
 */
export function renderMarkdownWithMath(source: string): string {
  const mathBlocks: string[] = [];
  const tokenFor = (tex: string, display: boolean) => {
    const index = mathBlocks.length;
    mathBlocks.push(katex.renderToString(tex, { displayMode: display, throwOnError: false, strict: 'ignore' }));
    return `MGMATHPH${index}TOKEN`;
  };

  let text = source || '';
  // Display math: $$...$$ and \[...\]
  text = text.replace(/\$\$([\s\S]+?)\$\$/g, (_m, tex: string) => tokenFor(tex.trim(), true));
  text = text.replace(/\\\[([\s\S]+?)\\\]/g, (_m, tex: string) => tokenFor(tex.trim(), true));
  // Inline math: \(...\) and $...$
  text = text.replace(/\\\(([\s\S]+?)\\\)/g, (_m, tex: string) => tokenFor(tex.trim(), false));
  text = text.replace(/(^|[^\\$])\$([^\n$]+?)\$/g, (m, prefix: string, tex: string) => {
    if (tex.trim() === '') return m;
    return prefix + tokenFor(tex.trim(), false);
  });

  const rawHtml = marked.parse(text, { async: false, gfm: true, breaks: true }) as string;
  const safeHtml = DOMPurify.sanitize(rawHtml, {
    USE_PROFILES: { html: true },
    FORBID_TAGS: ['style', 'script', 'iframe', 'object', 'embed', 'form', 'input', 'button'],
    FORBID_ATTR: ['style', 'onerror', 'onload', 'onclick'],
  });

  return safeHtml.replace(/MGMATHPH(\d+)TOKEN/g, (_m, idx: string) => mathBlocks[Number(idx)] ?? '');
}
