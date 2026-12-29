/*
    markdown.js — shows Markdown documents

    The document comes from a USB drive, so nothing in it is trusted: every
    element is made here, and text is only set as text. Of the HTML that
    documents contain, the tags below are understood, all others are left out
    and what is between them is shown. Pictures from the internet are not
    loaded, they would tell their server who reads the document.
*/
import { h } from './util.js';
import { colourLine, colourNodes, languageNamed } from './highlight.js';

const TAGS = new Set(['b', 'strong', 'i', 'em', 'u', 's', 'del', 'ins', 'mark', 'small', 'sub', 'sup', 'kbd', 'code', 'q', 'cite', 'var', 'samp']);
const LONG = 10000; // a paragraph longer than this is no document any more
const DEEP = 12;    // lists in quotes in lists …

const FENCE = /^ {0,3}(`{3,}|~{3,})\s*([^\s`{]*)/;
const RULE = /^ {0,3}(?:(?:\*[ \t]*){3,}|(?:-[ \t]*){3,}|(?:_[ \t]*){3,})$/;
const HEADING = /^ {0,3}(#{1,6})(?:[ \t]+(.*?))?(?:[ \t]+#+)?[ \t]*$/;
const ITEM = /^( {0,3})([-*+]|\d{1,9}[.)])(?:( +)(?=\S)|$| +$)/;
const QUOTE = /^ {0,3}> ?/;
const DIVIDER = /^ {0,3}\|?[ \t]*:?-+:?[ \t]*(?:\|[ \t]*:?-+:?[ \t]*)*\|?[ \t]*$/;
const DEFINITION = /^ {0,3}\[([^\]]+)\]:\s*<?([^\s>]+)>?(?:\s+["'(].*["')])?\s*$/;
const NOTES = { NOTE: 'Note', TIP: 'Tip', IMPORTANT: 'Important', WARNING: 'Warning', CAUTION: 'Caution' };

/*
    options: picture(path) the address of a picture on the drive
             follow(path)  opens what a link leads to
*/
export function renderMarkdown(text, options) {
    let lines = text.replace(/\t/g, '    ').split('\n');
    const doc = { ...options, links: new Map(), ids: new Map() };
    const out = [];
    if (/^---\s*$/.test(lines[0])) { // settings for the program that makes a page of it
        const end = lines.findIndex((l, i) => i && /^(?:---|\.\.\.)\s*$/.test(l));
        if (end > 0 && end < 200) { out.push(codeBlock(lines.slice(1, end), 'yaml')); lines = lines.slice(end + 1); }
    }
    let fenced = '';
    lines = lines.filter(line => {
        const fence = FENCE.exec(line);
        if (fence && (!fenced || line.trim().startsWith(fenced))) fenced = fenced ? '' : fence[1];
        const link = !fenced && DEFINITION.exec(line);
        if (link) doc.links.set(link[1].toLowerCase(), link[2]);
        return !link;
    });
    out.push(...blocks(lines, doc, 0));
    return h('article', { class: 'fv-md' }, out);
}

function codeBlock(lines, word) {
    const language = languageNamed(word || 'text');
    let state;
    const code = h('code');
    lines.forEach((line, i) => {
        const done = colourLine(language, line, state);
        state = done.state;
        code.append(...colourNodes(done.parts), i < lines.length - 1 ? '\n' : '');
    });
    return h('pre', { tabindex: '0', 'data-arrows': true }, code);
}

const indentOf = line => line.length - line.trimStart().length;
const startsBlock = line => FENCE.test(line) || HEADING.test(line) || RULE.test(line) || QUOTE.test(line);

/* ------------------------------------------------------------- blocks */

function blocks(lines, doc, depth) {
    const out = [];
    if (depth > DEEP) return [h('p', null, lines.join('\n'))];
    let i = 0;
    while (i < lines.length) {
        const line = lines[i];
        if (!line.trim()) { i++; continue; }

        let match = FENCE.exec(line);
        if (match) {
            const from = ++i, indent = indentOf(line), end = new RegExp('^ {0,3}' + match[1][0] + '{' + match[1].length + ',}\\s*$');
            while (i < lines.length && !end.test(lines[i])) i++;
            out.push(codeBlock(lines.slice(from, i++).map(l => l.slice(Math.min(indent, indentOf(l)))), match[2]));
            continue;
        }
        if (/^ {4}/.test(line)) {
            const from = i;
            while (i < lines.length && (/^ {4}/.test(lines[i]) || !lines[i].trim())) i++;
            const code = lines.slice(from, i).map(l => l.slice(4));
            while (!code[code.length - 1].trim()) code.pop();
            out.push(codeBlock(code));
            continue;
        }
        if ((match = HEADING.exec(line))) { out.push(heading(match[1].length, match[2] || '', doc)); i++; continue; }
        if (RULE.test(line)) { out.push(h('hr')); i++; continue; }
        if (QUOTE.test(line)) {
            const inner = [];
            while (i < lines.length && lines[i].trim() && (QUOTE.test(lines[i]) || !startsBlock(lines[i]))) inner.push(lines[i++].replace(QUOTE, ''));
            const kind = /^\[!(\w+)\]\s*$/.exec(inner[0]), title = kind && NOTES[kind[1].toUpperCase()];
            out.push(title ? h('blockquote', { class: 'fv-note ' + title.toLowerCase() }, h('b', null, title), blocks(inner.slice(1), doc, depth + 1))
                : h('blockquote', null, blocks(inner, doc, depth + 1)));
            continue;
        }
        if (ITEM.test(line)) { i = list(lines, i, doc, depth, out); continue; }
        if (line.includes('|') && i + 1 < lines.length && DIVIDER.test(lines[i + 1]) && cells(line).length === cells(lines[i + 1]).length) {
            i = table(lines, i, doc, out);
            continue;
        }
        if (/^ {0,3}<!--/.test(line)) {
            while (i < lines.length && !lines[i].includes('-->')) i++;
            if (i < lines.length) lines[i] = lines[i].slice(lines[i].indexOf('-->') + 3);
            continue;
        }

        const from = i++;
        let level = 0;
        while (i < lines.length && lines[i].trim()) {
            if ((match = /^ {0,3}(=+|-+)[ \t]*$/.exec(lines[i]))) { level = match[1][0] === '=' ? 1 : 2; break; }
            // A number in the middle of a sentence does not start a list, 1. does
            if (startsBlock(lines[i]) || ((match = ITEM.exec(lines[i])) && match[3] && (!/\d/.test(match[2]) || /^1\D$/.test(match[2])))) break;
            i++;
        }
        const text = lines.slice(from, i).map(l => l.trimStart()).join('\n').trimEnd();
        if (level) { i++; out.push(heading(level, text, doc)); continue; }
        const p = h('p', null, inline(text, doc));
        if (p.textContent.trim() || p.querySelector('img')) out.push(p);
    }
    return out;
}

function heading(level, text, doc) {
    const el = h('h' + level, null, inline(text, doc));
    // The names that GitHub gives them, for links inside the document
    const id = el.textContent.trim().toLowerCase().replace(/[^\p{L}\p{N}\s_-]/gu, '').replace(/\s/g, '-');
    const seen = doc.ids.get(id) || 0;
    doc.ids.set(id, seen + 1);
    el.dataset.anchor = seen ? id + '-' + seen : id;
    return el;
}

function list(lines, i, doc, depth, out) {
    const first = ITEM.exec(lines[i]), ordered = /\d/.test(first[2]), sign = first[2].slice(-1);
    const items = [];
    // Another sign starts another list
    const goesOn = line => { const m = ITEM.exec(line); return !!m && /\d/.test(m[2]) === ordered && m[2].slice(-1) === sign && !RULE.test(line); };
    let loose = false;
    while (i < lines.length && goesOn(lines[i])) {
        const match = ITEM.exec(lines[i]);
        const spaces = (match[3] || ' ').length, indent = match[1].length + match[2].length + (spaces > 4 ? 1 : spaces);
        const inner = [lines[i++].slice(indent)];
        while (i < lines.length) {
            const line = lines[i];
            if (!line.trim()) {
                let next = i + 1;
                while (next < lines.length && !lines[next].trim()) next++;
                if (next >= lines.length || (indentOf(lines[next]) < indent && !ITEM.test(lines[next]))) break;
                if (indentOf(lines[next]) < indent) { loose ||= goesOn(lines[next]); i = next; break; }
                loose = true;
                inner.push(...lines.slice(i, next).map(() => ''));
                i = next;
            } else if (indentOf(line) >= indent) {
                inner.push(line.slice(indent));
                i++;
            } else if (ITEM.test(line) || startsBlock(line) || !inner[inner.length - 1].trim()) {
                break;
            } else {
                inner.push(line.trimStart()); // the paragraph goes on
                i++;
            }
        }
        items.push(inner);
        while (i < lines.length && !lines[i].trim() && i + 1 < lines.length && ITEM.test(lines[i + 1])) i++;
    }
    const start = ordered ? parseInt(first[2], 10) : 1;
    out.push(h(ordered ? 'ol' : 'ul', { start: ordered && start !== 1 ? String(start) : null }, items.map(inner => {
        const task = /^\[([ xX])\]\s+/.exec(inner[0]);
        if (task) inner[0] = inner[0].slice(task[0].length);
        const content = blocks(inner, doc, depth + 1).flatMap(el => !loose && el.tagName === 'P' ? [...el.childNodes] : [el]);
        return h('li', { class: task ? 'fv-task' : null }, task && h('input', { type: 'checkbox', disabled: true, checked: task[1] !== ' ' }), content);
    })));
    return i;
}

// The cells of a line, "\|" is a sign in a cell
function cells(line) {
    line = line.trim().replace(/^\|/, '').replace(/([^\\]|^)\|$/, '$1');
    const out = [''];
    for (let i = 0; i < line.length; i++) {
        if (line[i] === '\\' && line[i + 1] === '|') out[out.length - 1] += line[++i];
        else if (line[i] === '|') out.push('');
        else out[out.length - 1] += line[i];
    }
    return out.map(cell => cell.trim());
}

function table(lines, i, doc, out) {
    const head = cells(lines[i]), sides = cells(lines[i + 1]).map(c => /^:.*:$/.test(c) ? 'center' : c.endsWith(':') ? 'right' : null);
    const row = (tag, line) => h('tr', null, head.map((_, n) => {
        const cell = h(tag, null, inline(line[n] || '', doc));
        if (sides[n]) cell.style.textAlign = sides[n];
        return cell;
    }));
    const body = h('tbody');
    const top = row('th', head);
    for (i += 2; i < lines.length && lines[i].trim() && !startsBlock(lines[i]); i++) body.append(row('td', cells(lines[i])));
    out.push(h('div', { class: 'fv-md-table', tabindex: '0', 'data-arrows': true }, h('table', null, h('thead', null, top), body)));
    return i;
}

/* ------------------------------------------------------- in the text */

// Whichever fits first in the text wins
const INLINE = new RegExp([
    /\\([!-/:-@[-`{-~])/,                                       // 1 a sign that means nothing
    /(?<ticks>`+)(?<code>[^`]|[^`][\s\S]*?[^`])\k<ticks>(?!`)/,
    /(?<bang>!?)\[(?<label>(?:[^[\]\\]|\\.|\[(?:[^[\]\\]|\\.|\[[^[\]]*\])*\])*)\](?:\(\s*(?:<(?<to1>[^<>\n]*)>|(?<to2>(?:[^\s()\\]|\\.|\([^\s()]*\))*))(?:\s+(?:"[^"]*"|'[^']*'|\([^)]*\)))?\s*\)|\[(?<ref>[^\]]*)\])?/,
    /<(?<auto>(?:https?:\/\/|mailto:)[^\s<>]+|[\w.+-]+@[\w-]+(?:\.[\w-]+)+)>/,
    /<!--[\s\S]*?-->|<(?:script|style)\b[\s\S]*?<\/(?:script|style)>/,
    /<(?<shut>\/?)(?<tag>[a-zA-Z][\w-]*)(?<attributes>(?:\s+[\w:-]+(?:\s*=\s*(?:"[^"]*"|'[^']*'|[^\s"'>]+))?)*)\s*\/?>/,
    /(?<url>https?:\/\/[^\s<>]*[^\s<>.,:;"')\]!?*_~])/,
    /(?<three>\*\*\*|___)(?=\S)(?<both>[\s\S]*?\S)\k<three>/,
    /(?<two>\*\*|__)(?=\S)(?<strong>[\s\S]*?\S[*_]?)\k<two>/,
    /(?<one>[*_])(?=[^\s*_])(?<em>(?:[^*_]|\*\*[^*]*\*\*|[*_](?=\w))*?[^\s*])\k<one>(?!\w)/,
    /~~(?=\S)(?<gone>[\s\S]*?\S)~~/,
    /(?<entity>&(?:#\d{1,7}|#[xX][\da-fA-F]{1,6}|[a-zA-Z][\da-zA-Z]{1,30});)/,
    /(?<br> {2,}\n|\\\n)/
].map(r => r.source).join('|'), 'g');

const attribute = (text, name) => {
    const found = new RegExp('(?:^|\\s)' + name + '\\s*=\\s*(?:"([^"]*)"|\'([^\']*)\'|([^\\s"\'>]+))', 'i').exec(text || '');
    return found ? found[1] ?? found[2] ?? found[3] : '';
};
const plain = text => text.replace(/\\([!-/:-@[-`{-~])/g, '$1');
const entity = text => new DOMParser().parseFromString(text, 'text/html').body.textContent;

function inline(text, doc, depth = 0) {
    if (text.length > LONG || depth > DEEP) return [text];
    const root = [];
    const open = []; // tags of the document that are not closed yet
    const put = (...nodes) => { const to = open[open.length - 1]; if (to) to.el.append(...nodes); else root.push(...nodes); };
    const inside = t => inline(t, doc, depth + 1);
    let at = 0;
    INLINE.lastIndex = 0;
    for (let m; (m = INLINE.exec(text));) {
        const g = m.groups, end = INLINE.lastIndex;
        // snake_case has no emphasis in it
        const underscore = (g.one || g.two || g.three || '')[0] === '_';
        if (underscore && /\w/.test(text[m.index - 1] || '')) { INLINE.lastIndex = m.index + 1; continue; }
        put(text.slice(at, m.index));
        if (m[1]) put(m[1]);
        else if (g.ticks) put(h('code', null, g.code.replace(/\n/g, ' ').replace(/^ (.*\S.*) $/, '$1')));
        else if (g.label !== undefined) put(...linked(g, m[0], doc, inside));
        else if (g.auto) put(outside(g.auto.includes(':') ? g.auto : 'mailto:' + g.auto, [g.auto]));
        else if (g.tag) html(g, m[0], doc, open, put);
        else if (g.url) put(outside(g.url, [g.url]));
        else if (g.three) put(h('strong', null, h('em', null, inside(g.both))));
        else if (g.two) put(h('strong', null, inside(g.strong)));
        else if (g.one) put(h('em', null, inside(g.em)));
        else if (g.gone) put(h('del', null, inside(g.gone)));
        else if (g.entity) put(entity(g.entity));
        else if (g.br) put(h('br'));
        at = INLINE.lastIndex = end; // inside() has used the same pattern
    }
    put(text.slice(at));
    return root;
}

function html(g, whole, doc, open, put) {
    const tag = g.tag.toLowerCase();
    if (tag === 'br') put(h('br'));
    else if (tag === 'img' && !g.shut) put(...picture(attribute(g.attributes, 'src'), attribute(g.attributes, 'alt'), doc, attribute(g.attributes, 'width')));
    else if (g.shut) {
        let i = open.length - 1;
        while (i >= 0 && open[i].tag !== tag) i--;
        if (i >= 0) open.length = i;
    } else if (!whole.endsWith('/>') && (TAGS.has(tag) || tag === 'a')) {
        const el = tag === 'a' ? link(attribute(g.attributes, 'href'), [], doc) : h(tag);
        if (!(el instanceof Element)) return;
        put(el);
        open.push({ tag, el });
    }
}

function linked(g, whole, doc, inside) {
    let to = g.to1 ?? g.to2;
    if (to === undefined) to = doc.links.get((g.ref || g.label).toLowerCase());
    if (to === undefined) return [g.bang + '[', ...inside(g.label), ']' + (g.ref === undefined ? '' : '[' + g.ref + ']')];
    to = plain(to);
    if (g.bang) return picture(to, plain(g.label), doc);
    return [link(to, inside(g.label), doc)];
}

const outside = (url, content) => h('a', { href: url, target: '_blank', rel: 'noopener noreferrer', title: url }, content);

// An element or, when it leads nowhere that is safe, only its content
function link(to, content, doc) {
    to = to.trim();
    if (/^(?:https?:\/\/|mailto:|tel:)/i.test(to)) return outside(to, content);
    if (to.startsWith('//')) return outside('https:' + to, content);
    if (!to || /^[^/?#]*:/.test(to)) return h('span', null, content);
    return h('a', { href: '#', title: to, onclick: e => {
        e.preventDefault();
        if (!to.startsWith('#')) { doc.follow(decoded(to)); return; }
        const id = decoded(to.slice(1)).toLowerCase();
        const target = [...e.currentTarget.closest('.fv-md').querySelectorAll('[data-anchor]')].find(el => el.dataset.anchor === id);
        if (target) target.scrollIntoView({ block: 'start' });
    } }, content);
}

function picture(to, alt, doc, width) {
    to = to.trim();
    if (/^(?:https?:)?\/\//i.test(to)) return [h('span', { class: 'fv-away', title: 'Pictures from the internet are not loaded' }, link(to, [alt || to], doc))];
    if (!/^data:image\//i.test(to) && (!to || /^[^/?#]*:/.test(to))) return [alt];
    const img = h('img', { src: /^data:/i.test(to) ? to : doc.picture(decoded(to)), alt, loading: 'lazy' });
    if (/^\d+%?$/.test(width || '')) img.style.width = width.endsWith('%') ? width : width + 'px';
    return [img];
}

function decoded(path) {
    if (!path.startsWith('#')) path = path.replace(/[?#].*$/, '') || path;
    try { return decodeURIComponent(path); } catch { return path; }
}
