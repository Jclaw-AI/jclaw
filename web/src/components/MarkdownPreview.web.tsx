import React from 'react';
import {colors, radii} from '../theme/tokens';
import {parseBlocks, type Block, type Inline} from './markdownLite';
const S = {
  h1: {fontSize: 22, lineHeight: 1.35, margin: '0 0 14px', color: colors.text},
  h2: {fontSize: 18, lineHeight: 1.4, margin: '20px 0 10px', color: colors.text},
  h3: {fontSize: 15, lineHeight: 1.45, margin: '16px 0 8px', color: colors.text},
  p: {fontSize: 13.5, lineHeight: 1.7, margin: '0 0 10px', color: colors.text},
  a: {color: colors.brand},
  list: {margin: '0 0 12px', paddingLeft: 24, color: colors.text},
  li: {fontSize: 13.5, lineHeight: 1.65, marginBottom: 3},
  quote: {
    margin: '10px 0',
    padding: '2px 12px',
    borderLeft: `3px solid ${colors.brand}`,
    color: colors.text2,
  },
  pre: {
    overflowX: 'auto',
    padding: 12,
    borderRadius: radii.control,
    background: '#0f172a',
    color: '#e2e8f0',
    fontSize: 12.5,
    lineHeight: 1.6,
  },
  code: {fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace'},
  table: {width: '100%', borderCollapse: 'collapse', marginBottom: 12, fontSize: 12.5},
  th: {
    padding: '7px 9px',
    border: `1px solid ${colors.border}`,
    background: colors.surface2,
    color: colors.text,
    textAlign: 'left',
  },
  td: {
    padding: '7px 9px',
    border: `1px solid ${colors.border}`,
    color: colors.text,
    verticalAlign: 'top',
  },
  hr: {border: 0, borderTop: `1px solid ${colors.border}`, margin: '14px 0'},
  img: {display: 'block', maxWidth: '100%', borderRadius: 6, margin: '8px 0'},
} as Record<string, React.CSSProperties>;
function inlineNodes(nodes: Inline[], kp: string): React.ReactNode[] {
  return nodes.map((n, k) => {
    const key = `${kp}-${k}`;
    switch (n.t) {
      case 'text':
        return <React.Fragment key={key}>{n.v}</React.Fragment>;
      case 'code':
        return (
          <code key={key} style={S.code}>
            {n.v}
          </code>
        );
      case 'strong':
        return <strong key={key}>{inlineNodes(n.c, key)}</strong>;
      case 'em':
        return <em key={key}>{inlineNodes(n.c, key)}</em>;
      case 'del':
        return <del key={key}>{inlineNodes(n.c, key)}</del>;
      case 'img':
        return <img key={key} src={n.src} alt={n.alt} style={S.img} />;
      case 'link':
        return (
          <a key={key} href={n.href} target="_blank" rel="noopener noreferrer" style={S.a}>
            {inlineNodes(n.c, key)}
          </a>
        );
    }
  });
}
function blockNodes(blocks: Block[], kp: string): React.ReactNode[] {
  return blocks.map((b, k) => {
    const key = `${kp}-${k}`;
    switch (b.t) {
      case 'p':
        return (
          <p key={key} style={S.p}>
            {inlineNodes(b.c, key)}
          </p>
        );
      case 'hr':
        return <hr key={key} style={S.hr} />;
      case 'h': {
        const H = `h${b.level}` as 'h1';
        return (
          <H key={key} style={b.level === 1 ? S.h1 : b.level === 2 ? S.h2 : S.h3}>
            {inlineNodes(b.c, key)}
          </H>
        );
      }
      case 'pre':
        return (
          <pre key={key} style={S.pre}>
            <code className={b.lang ? `language-${b.lang}` : undefined} style={S.code}>
              {b.v}
            </code>
          </pre>
        );
      case 'quote':
        return (
          <blockquote key={key} style={S.quote}>
            {blockNodes(b.c, key)}
          </blockquote>
        );
      case 'list': {
        const L = b.ordered ? 'ol' : 'ul';
        return (
          <L key={key} style={S.list} start={b.ordered && b.start !== 1 ? b.start : undefined}>
            {b.items.map((it, m) => (
              <li key={`${key}-${m}`} style={S.li}>
                {it.checked !== null && (
                  <>
                    <input
                      type="checkbox"
                      checked={it.checked}
                      readOnly
                      style={{marginRight: 5}}
                    />{' '}
                  </>
                )}
                {b.loose
                  ? blockNodes(it.c, `${key}-${m}`)
                  : it.c.map((x, n2) =>
                      x.t === 'p' ? (
                        <React.Fragment key={`${key}-${m}-${n2}`}>
                          {inlineNodes(x.c, `${key}-${m}-${n2}`)}
                        </React.Fragment>
                      ) : (
                        blockNodes([x], `${key}-${m}-${n2}`)
                      ),
                    )}
              </li>
            ))}
          </L>
        );
      }
      case 'table':
        return (
          <table key={key} style={S.table}>
            <thead>
              <tr>
                {b.head.map((c, m) => (
                  <th key={m} style={{...S.th, textAlign: b.align[m] || 'left'}}>
                    {inlineNodes(c, `${key}-h-${m}`)}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {b.rows.map((r, m) => (
                <tr key={m}>
                  {r.map((c, n2) => (
                    <td key={n2} style={{...S.td, textAlign: b.align[n2] || 'left'}}>
                      {inlineNodes(c, `${key}-${m}-${n2}`)}
                    </td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        );
    }
  });
}
export function MarkdownPreview({content, emptyText = ''}: {content: string; emptyText?: string}) {
  const value = content.trim() || emptyText;
  return (
    <div style={{minWidth: 0, overflowWrap: 'anywhere'}}>{blockNodes(parseBlocks(value), 'b')}</div>
  );
}
