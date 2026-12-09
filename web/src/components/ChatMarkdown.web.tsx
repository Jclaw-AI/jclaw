import React, {type CSSProperties} from 'react';
import {StyleProp, StyleSheet, TextStyle} from 'react-native';
import {parseBlocks, type Block, type Inline} from './markdownLite';
import {colors, radii} from '../theme/tokens';
import {type ChatMarkdownProps} from './ChatMarkdown';
import {toCssTextStyle} from './chatMarkdownStyle';
import {normalizeLooseTables, openResourceInApp, resourceIdFromLink} from '../shared/resourceLinks';
import {openExternalUrl} from '../shared/openExternalUrl';
function cssStyle(style?: StyleProp<TextStyle>): CSSProperties {
  return toCssTextStyle(StyleSheet.flatten(style) as Record<string, unknown>) as CSSProperties;
}
export function ChatMarkdown({
  children,
  style,
  linkStyle,
  selectable = true,
  onOpenLink,
}: ChatMarkdownProps) {
  const value = String(children || '');
  if (!value) return null;
  const baseStyle = cssStyle(style);
  const anchorStyle = cssStyle(linkStyle);
  const openLink = (url: string) => {
    const resourceId = resourceIdFromLink(url);
    if (resourceId) {
      openResourceInApp(resourceId);
      return;
    }
    if (onOpenLink) onOpenLink(url);
    else openExternalUrl(url);
  };
  const renderInline = (nodes: Inline[], keyPrefix: string): React.ReactNode[] =>
    nodes.map((n, k) => {
      const key = `${keyPrefix}-${k}`;
      switch (n.t) {
        case 'text':
          return <React.Fragment key={key}>{n.v}</React.Fragment>;
        case 'code':
          return (
            <code key={key} style={styles.inlineCode}>
              {n.v}
            </code>
          );
        case 'strong':
          return (
            <strong key={key} style={styles.strong}>
              {renderInline(n.c, key)}
            </strong>
          );
        case 'em':
          return <em key={key}>{renderInline(n.c, key)}</em>;
        case 'del':
          return (
            <del key={key} style={styles.deleted}>
              {renderInline(n.c, key)}
            </del>
          );
        case 'img':
          return <img key={key} src={n.src} alt={n.alt} style={styles.image} />;
        case 'link':
          return (
            <a
              key={key}
              href={n.href}
              style={
                resourceIdFromLink(n.href || '')
                  ? {...styles.link, ...anchorStyle, ...styles.resourceLink}
                  : {...styles.link, ...anchorStyle}
              }
              onClick={(event) => {
                event.preventDefault();
                if (n.href) openLink(n.href);
              }}
            >
              {resourceIdFromLink(n.href || '') ? '📄 ' : null}
              {renderInline(n.c, key)}
            </a>
          );
      }
    });
  const renderBlocks = (blocks: Block[], keyPrefix: string): React.ReactNode[] =>
    blocks.map((b, k) => {
      const key = `${keyPrefix}-${k}`;
      switch (b.t) {
        case 'p':
          return (
            <p key={key} style={styles.paragraph}>
              {renderInline(b.c, key)}
            </p>
          );
        case 'hr':
          return <hr key={key} style={styles.hr} />;
        case 'h': {
          const H = `h${b.level}` as 'h1';
          const hs =
            b.level === 1
              ? styles.h1
              : b.level === 2
                ? styles.h2
                : b.level === 3
                  ? styles.h3
                  : styles.h4;
          return (
            <H key={key} style={hs}>
              {renderInline(b.c, key)}
            </H>
          );
        }
        case 'pre':
          return (
            <pre key={key} style={styles.codeBlock}>
              <code
                className={b.lang ? `language-${b.lang}` : undefined}
                style={styles.codeBlockText}
              >
                {b.v}
              </code>
            </pre>
          );
        case 'quote':
          return (
            <blockquote key={key} style={styles.quote}>
              {renderBlocks(b.c, key)}
            </blockquote>
          );
        case 'list': {
          const L = b.ordered ? 'ol' : 'ul';
          return (
            <L
              key={key}
              style={styles.list}
              start={b.ordered && b.start !== 1 ? b.start : undefined}
            >
              {b.items.map((it, m) => (
                <li key={`${key}-${m}`} style={styles.listItem}>
                  {it.checked !== null && (
                    <>
                      <input
                        type="checkbox"
                        checked={it.checked}
                        readOnly
                        style={styles.checkbox}
                      />{' '}
                    </>
                  )}
                  {b.loose
                    ? renderBlocks(it.c, `${key}-${m}`)
                    : it.c.map((x, n2) =>
                        x.t === 'p' ? (
                          <React.Fragment key={`${key}-${m}-${n2}`}>
                            {renderInline(x.c, `${key}-${m}-${n2}`)}
                          </React.Fragment>
                        ) : (
                          renderBlocks([x], `${key}-${m}-${n2}`)
                        ),
                      )}
                </li>
              ))}
            </L>
          );
        }
        case 'table':
          return (
            <div key={key} style={styles.tableScroll}>
              <table style={styles.table}>
                <thead style={styles.tableHead}>
                  <tr>
                    {b.head.map((c, m) => (
                      <th
                        key={m}
                        style={{...styles.tableHeaderCell, textAlign: b.align[m] || 'left'}}
                      >
                        {renderInline(c, `${key}-h-${m}`)}
                      </th>
                    ))}
                  </tr>
                </thead>
                <tbody>
                  {b.rows.map((r, m) => (
                    <tr key={m}>
                      {r.map((c, n2) => (
                        <td
                          key={n2}
                          style={{...styles.tableCell, textAlign: b.align[n2] || 'left'}}
                        >
                          {renderInline(c, `${key}-${m}-${n2}`)}
                        </td>
                      ))}
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          );
      }
    });
  return (
    <div
      style={{
        ...styles.root,
        ...baseStyle,
        userSelect: selectable ? 'text' : 'none',
      }}
    >
      {renderBlocks(parseBlocks(normalizeLooseTables(value)), 'b')}
    </div>
  );
}
const styles: Record<string, CSSProperties> = {
  root: {
    minWidth: 0,
    maxWidth: '100%',
    overflowWrap: 'anywhere',
    cursor: 'text',
    marginBottom: -4,
  },
  paragraph: {
    margin: '0 0 4px',
    whiteSpace: 'pre-wrap',
  },
  h1: {fontSize: '1em', lineHeight: 1.5, fontWeight: 650, margin: '8px 0 3px'},
  h2: {fontSize: '1em', lineHeight: 1.5, fontWeight: 650, margin: '8px 0 3px'},
  h3: {fontSize: '1em', lineHeight: 1.5, fontWeight: 600, margin: '6px 0 2px'},
  h4: {fontSize: '1em', lineHeight: 1.5, fontWeight: 600, margin: '6px 0 2px'},
  strong: {fontWeight: 600},
  deleted: {color: colors.muted},
  link: {color: colors.brand, textDecoration: 'underline'},
  resourceLink: {
    textDecoration: 'none',
    fontWeight: 500,
    background: colors.brandSoft,
    borderRadius: 6,
    padding: '1px 6px',
  },
  list: {margin: '2px 0 4px', paddingLeft: 18},
  listItem: {margin: '1px 0', whiteSpace: 'pre-wrap'},
  quote: {
    margin: '4px 0 6px',
    padding: '1px 0 1px 9px',
    borderLeft: `3px solid ${colors.border}`,
    color: colors.text2,
  },
  inlineCode: {
    fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace',
    fontSize: 13,
    background: 'rgba(15,23,42,0.07)',
    borderRadius: 4,
    padding: '1px 3px',
  },
  codeBlock: {
    margin: '5px 0 7px',
    padding: 10,
    overflowX: 'auto',
    borderRadius: radii.control,
    background: '#0f172a',
    color: '#e2e8f0',
    fontSize: 12.5,
    lineHeight: '18px',
  },
  codeBlockText: {
    fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace',
    color: 'inherit',
    background: 'transparent',
  },
  hr: {border: 0, borderTop: `1px solid ${colors.border}`, margin: '7px 0'},
  tableScroll: {maxWidth: '100%', overflowX: 'auto', margin: '5px 0 7px'},
  table: {borderCollapse: 'collapse', fontSize: 12.5, lineHeight: '18px'},
  tableHead: {background: colors.surface2},
  tableHeaderCell: {
    padding: '6px 8px',
    border: `1px solid ${colors.border}`,
    color: colors.text,
    fontWeight: 650,
    textAlign: 'left',
  },
  tableCell: {
    padding: '6px 8px',
    border: `1px solid ${colors.border}`,
    color: colors.text,
    verticalAlign: 'top',
  },
  checkbox: {margin: '0 5px 0 0', verticalAlign: 'middle'},
  image: {display: 'block', maxWidth: '100%', maxHeight: 260, borderRadius: 6, margin: '5px 0'},
};
