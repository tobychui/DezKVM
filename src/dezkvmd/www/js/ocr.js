/*
    ocr.js — reads text from the remote picture

    Based on tesseract.js, which runs in the browser. The program and the
    data for English are part of dezkvmd (vendor/tesseract), the data for
    other languages comes from the internet when it is used first.
*/
import { h, store, toast, toastError, copyText } from './util.js';
import { selectArea, grab } from './area.js';

const LANGUAGES = {
    eng: 'English', chi_sim: 'Chinese (simplified)', chi_tra: 'Chinese (traditional)', jpn: 'Japanese', kor: 'Korean',
    ara: 'Arabic', rus: 'Russian', fra: 'French', deu: 'German', spa: 'Spanish', por: 'Portuguese', ita: 'Italian',
    nld: 'Dutch', pol: 'Polish', tur: 'Turkish', vie: 'Vietnamese', tha: 'Thai', hin: 'Hindi'
};
const NO_SPACES = ['chi_sim', 'chi_tra', 'jpn', 'kor']; // spaces between their characters are mistakes
const VENDOR = '/vendor/tesseract';

const language = () => (store.get('dezkvm.ocr.lang', 'eng') in LANGUAGES ? store.get('dezkvm.ocr.lang', 'eng') : 'eng');
const withoutSpaces = text => text.replace(/[ \t\u00A0\u3000]+/g, '');

let loading = null;
function loadTesseract() {
    loading = loading || new Promise((resolve, reject) => {
        const script = h('script', { src: VENDOR + '/tesseract.min.js' });
        script.addEventListener('load', () => resolve(window.Tesseract));
        script.addEventListener('error', () => { loading = null; reject(new Error('The text recognition could not be loaded.')); });
        document.head.append(script);
    });
    return loading;
}

async function recognize(canvas, lang, progress) {
    const Tesseract = await loadTesseract();
    const worker = await Tesseract.createWorker(lang, 1, {
        workerPath: VENDOR + '/worker.min.js',
        corePath: VENDOR + '/tesseract-core-simd-lstm.wasm.js',
        workerBlobURL: false,
        ...(lang === 'eng' ? { langPath: VENDOR } : {}),
        logger: m => { if (m.status === 'recognizing text') progress(m.progress); }
    });
    try {
        return (await worker.recognize(canvas)).data.text.trim();
    } finally {
        worker.terminate();
    }
}

// The content of the "Read text" box in the toolbar
export function readTextBox(viewer, popover) {
    const select = h('select', { 'aria-label': 'Language', onchange: () => { store.set('dezkvm.ocr.lang', select.value); note(); } },
        Object.entries(LANGUAGES).map(([code, name]) => h('option', { value: code }, name)));
    select.value = language();
    const internet = h('p', { class: 'v-note' }, 'The data for this language comes from the internet when it is used first.');
    const note = () => { internet.hidden = select.value === 'eng'; };
    note();

    const status = h('p', { class: 'v-note', role: 'status', hidden: true });
    const text = h('textarea', { rows: 7, spellcheck: 'false', 'aria-label': 'Text' });
    const spaces = h('input', { type: 'checkbox' });
    let raw = '';
    const fill = () => { text.value = spaces.checked ? withoutSpaces(raw) : raw; };
    spaces.addEventListener('change', fill);
    const copy = h('button', { class: 'v-btn primary', onclick: async () => {
        try { await copyText(text.value); toast('Text copied'); popover.close(); } catch (err) { toastError(err); }
    } }, 'Copy');
    const result = h('div', { class: 'v-stack', hidden: true }, text,
        h('label', { class: 'v-check' }, spaces, 'Remove all spaces'), h('div', { class: 'v-row-end' }, copy));

    async function read(whole) {
        const session = viewer.session;
        const area = whole ? null : await popover.hideWhile(() => selectArea(session.video, 'Mark the text with the mouse.'));
        if (!whole && !area) return;
        const lang = language();
        result.hidden = true;
        status.hidden = false;
        status.textContent = 'Reading…';
        try {
            raw = await recognize(grab(session.video, area), lang, done => {
                status.textContent = 'Reading… ' + Math.round(done * 100) + '%';
            });
            status.hidden = !!raw;
            if (!raw) { status.textContent = 'No text found there.'; return; }
            spaces.checked = NO_SPACES.includes(lang);
            fill();
            if (session.prefs.direct_ocr_to_clipboard) {
                try { await copyText(text.value); toast('Text copied'); popover.close(); return; } catch { /* show it instead */ }
            }
            result.hidden = false;
            popover.open();
            text.focus();
        } catch (err) {
            status.textContent = 'That did not work: ' + (err.message || err);
        }
    }

    return h('div', { class: 'v-stack' },
        h('label', { class: 'v-field' }, 'Language', select), internet,
        h('div', { class: 'v-buttons' },
            h('button', { class: 'v-btn primary', onclick: () => read(false) }, 'Mark the text'),
            h('button', { class: 'v-btn', onclick: () => read(true) }, 'Whole screen')),
        status, result);
}
