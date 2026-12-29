/*
    page.js — the parts that all pages beside the menu are made of
*/
import { h, show, setText } from './util.js';
import { icon } from './icons.js';

// A page: its title with actions at the right, and the content that scrolls.
// A page module has title, build() and setVisible(on); build() runs when the
// page is opened for the first time.
export function newPage(title, actions, ...content) {
    const heading = h('h1', null, title);
    const body = h('div', { class: 'pg-body' }, ...content);
    return {
        heading, body,
        el: h('main', { class: 'page', hidden: true }, h('header', { class: 'pg-head' }, heading, actions), body)
    };
}

// A part of a page. Lines separate the parts, not boxes.
export function section(title, extra, ...content) {
    return h('section', { class: 'sec' }, title && h('header', { class: 'sec-head' }, h('h2', null, title), extra), ...content);
}

// "All ports >"
export const moreLink = (text, to) => h('a', { class: 'more', href: '#/' + to }, text, icon('right', 13));

export function fact(name) {
    const value = h('dd');
    return { value, set: text => setText(value, text || '–'), el: h('div', { class: 'fact' }, h('dt', null, name), value) };
}
export const facts = list => h('dl', { class: 'facts' }, list.map(f => f.el));

// Rows of text with buttons, or a sentence when there is nothing
export function newList(empty) {
    const rows = h('div', { class: 'rows' }), none = h('p', { class: 'v-note' }, empty);
    return {
        el: h('div', null, rows, none),
        draw(list) {
            rows.replaceChildren(...list);
            show(rows, list.length > 0);
            show(none, !list.length);
        }
    };
}
export const row = (first, title, note, ...rest) => h('div', { class: 'row' }, first,
    h('div', { class: 'row-text' }, h('b', null, title), note && h('small', null, note)), ...rest);

// The parts of a group of settings
export const part = (title, ...content) => h('div', { class: 'st-part' }, title && h('h3', null, title), content);
export const button = (text, onclick, kind = '') => h('button', { class: 'v-btn ' + kind, type: 'button', onclick }, text);
