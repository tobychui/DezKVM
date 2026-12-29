/*
    typing.js — sends text to the remote computer as key presses. The host
    types it, so a slow connection does not slow it down.
*/
import { h, toast, setText, openModal, closeModal } from './util.js';
import { layout } from './layouts.js';

const MAX_LENGTH = 4000; // the host takes 16 KB
const PREVIEW_LENGTH = 300;

// Types the text and shows how far it is. Returns true when it was not stopped.
async function typeText(viewer, text, view) {
    const input = viewer.session.input;
    if (!input.active) {
        toast(input.open ? 'Take over the keyboard first.' : 'The keyboard is not connected.', 'error');
        return false;
    }
    view.stop.onclick = () => input.stopTyping();
    view.bar.value = 0;
    view.busy(true);
    const { status, typed = 0, missing } = await input.type(text, (done, all) => { view.bar.value = done / all; });
    view.busy(false);
    const count = typed === 1 ? '1 character' : typed + ' characters';
    if (status === 'stopped') toast('Stopped after ' + count + '.');
    else if (status === 'watching') toast('Somebody else has the keyboard now. ' + count + ' typed.', 'warning', 6000);
    else if (status !== 'ok') toast('The keyboard connection was lost while typing.', 'error');
    else if (missing) toast('No key exists for: ' + missing, 'warning', 6000);
    else toast(count + ' typed');
    return status === 'ok';
}

// The content of the "Type text" box in the toolbar
export function typeTextBox(viewer, popover) {
    const text = h('textarea', {
        rows: 6, maxlength: MAX_LENGTH, spellcheck: 'false', 'aria-label': 'Text to type',
        placeholder: 'Text to type on the remote computer', oninput: () => count()
    });
    const counter = h('span', { class: 'v-note' });
    const count = () => setText(counter, text.value.length + ' of ' + MAX_LENGTH);
    count();
    const bar = h('progress', { max: 1, value: 0 });
    const stop = h('button', { class: 'v-btn' }, 'Stop');
    const send = h('button', { class: 'v-btn primary' }, 'Type it');
    const working = h('div', { class: 'v-row', hidden: true }, bar, stop);
    const ready = h('div', { class: 'v-row' }, counter, send);
    const view = {
        bar, stop,
        busy(on) { working.hidden = !on; ready.hidden = on; text.disabled = on; }
    };
    async function start() {
        if (!text.value) return;
        if (await typeText(viewer, text.value, view)) { text.value = ''; count(); popover.close(); }
    }
    send.addEventListener('click', start);
    text.addEventListener('keydown', e => { if (e.key === 'Enter' && e.ctrlKey) start(); });
    const needs = h('span');
    popover.onOpen = () => {
        setText(needs, 'The remote computer has to use the layout ' + layout().name +
            (layout().id === 'jp' ? ', with the Japanese input switched off. ' : '. '));
        text.focus();
    };
    popover.fill = value => {
        text.value = value.slice(0, MAX_LENGTH);
        count();
        if (value.length > MAX_LENGTH) toast('Only the first ' + MAX_LENGTH + ' characters fit.', 'warning');
        return start();
    };
    return h('div', { class: 'v-stack' }, text, ready, working,
        h('p', { class: 'v-note' }, needs, h('button', { class: 'v-link', onclick: () => { popover.close(); viewer.openPanel('input'); } }, 'Change')));
}

// Asks what Ctrl+V should do. keys is the name of the pressed keys.
export function askPaste(viewer, text, keys) {
    let answer = () => {};
    const box = h('div', { class: 'ui small modal', role: 'dialog', 'aria-label': 'Paste' },
        h('div', { class: 'header' }, 'Paste'),
        h('div', { class: 'content' },
            h('p', null, 'This text is in the clipboard of this computer:'),
            h('pre', { class: 'v-paste' }, text.length > PREVIEW_LENGTH ? text.slice(0, PREVIEW_LENGTH) + '…' : text)),
        h('div', { class: 'actions' },
            h('button', { class: 'ui basic button cancel' }, 'Cancel'),
            h('button', { class: 'ui button', onclick: () => {
                answer = () => viewer.session && viewer.session.input.sendPasteKeys();
                closeModal(box);
            } }, 'Send ' + keys),
            h('button', { class: 'ui primary button', onclick: () => {
                answer = () => viewer.typeText(text);
                closeModal(box);
            } }, 'Type the text')));
    openModal(box, { onHidden: () => { setTimeout(() => { box.remove(); answer(); }); } });
}
