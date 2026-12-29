/*
    host-machine.js — two parts of the developer settings: the defaults that
    suit the hardware of this host, and the factory reset, which keeps them.
    Backend: machine_handlers.go and factory_reset.go.
*/
import { h, api, show, setText, toast, openModal, closeModal, submitting, formatBytes } from './util.js';
import { host, ports, portWorks } from './ports.js';
import { resolutionsOf, allOf, resolutionName } from './resolutions.js';
import { part, button } from './page.js';

const RESET_WORD = 'RESET'; // resetWord in developer_handlers.go

// Without a capture card to ask: what the usual ones offer
const USUAL = [[1920, 1080], [1280, 720], [1024, 768], [800, 600], [640, 480]].flatMap(size => [30, 25, 20, 10].map(fps => [...size, fps]));

const field = (id, name, input) => [h('label', { for: id }, name), input];

/* -------------------------------------------- defaults of the machine */

export function newMachineDefaults() {
    const resolution = h('select', { id: 'dmResolution' });
    const stream = h('select', { id: 'dmStream', onchange: draw }, h('option', { value: 'mjpeg' }, 'MJPEG'), h('option', { value: 'webrtc' }, 'WebRTC (H.264)'));
    const encoder = h('select', { id: 'dmEncoder' });
    const mbit = h('input', { type: 'number', id: 'dmBitrate', min: 0.5, max: 50, step: 0.5, required: true });
    const everywhere = h('input', { type: 'checkbox', id: 'dmEverywhere' });
    const problem = h('p', { class: 'dv-problem', role: 'alert', hidden: true });
    const back = button('Back to the built-in ones', () => save({ built_in: true, everywhere: everywhere.checked }).catch(err => setText(error, err.message)));
    const error = h('div', { class: 'mt-error', role: 'alert' });
    const webrtc = h('div', { class: 'st-more' }, field('dmEncoder', 'Encoder for WebRTC', encoder), field('dmBitrate', 'Mbps for WebRTC', mbit));
    const file = h('p', { class: 'v-note' });
    const form = h('form', { class: 'st-form' }, field('dmResolution', 'Resolution', resolution), field('dmStream', 'Stream', stream), webrtc,
        h('label', { class: 'v-check', for: 'dmEverywhere' }, everywhere, 'Use them on all ports now'),
        h('small', null, 'Also where somebody chose something else. The picture of these ports stops for a moment.'),
        error, h('div', { class: 'v-buttons' }, h('button', { class: 'v-btn primary', type: 'submit' }, 'Save'), back));
    submitting(form, () => {
        const [width, height, fps] = resolution.value.split('x').map(Number);
        return save({ width, height, fps, stream: stream.value, encoder: encoder.value, bitrate_kbps: Math.round(Number(mbit.value) * 1000), everywhere: everywhere.checked });
    });

    let now = null, lists = [], encoders = [];

    async function save(changes) {
        setText(error, '');
        fill(await api('POST', '/api/v1/developer/machine', changes));
        toast('The defaults of this machine are saved');
    }

    function draw() { show(webrtc, stream.value === 'webrtc'); }

    // select with the current value, even if nothing else offers it
    function options(select, list, value) {
        if (!list.some(([v]) => v === value)) list = [[value, value], ...list];
        select.replaceChildren(...list.map(([v, name, disabled]) => h('option', { value: v, disabled: disabled && v !== value }, name)));
        select.value = value;
    }

    function fill(answer) {
        now = answer;
        const d = now.defaults, own = [d.width, d.height, d.fps];
        options(resolution, allOf([...(lists.length ? lists : [USUAL]), [own]]).map(r => [r.join('x'), resolutionName(r)]), own.join('x'));
        options(encoder, [['auto', 'Automatic'], ...encoders.map(e => [e.backend + (e.variant ? ':' + e.variant : ''), e.label + (e.available ? '' : ' (not available)'), !e.available])], d.encoder);
        stream.value = d.stream;
        mbit.value = d.bitrate_kbps / 1000;
        everywhere.checked = false;
        show(back, now.stored || !!now.problem);
        show(problem, !!now.problem);
        setText(problem, now.problem ? 'The file ' + now.file + ' cannot be used, so the built-in defaults count: ' + now.problem + '. Saving here repairs it.' : '');
        setText(file, (now.stored ? 'Stored in the file ' : 'These are the built-in ones. Your own are stored in the file ') + now.file +
            '. The factory reset and a restored backup leave it alone, and a copy of the SD card has it too.');
        draw();
    }

    return {
        el: part('Defaults for this machine', h('p', { class: 'v-note' },
            'How the ports send their picture until somebody chooses something else for a port. A small board may not keep up with 1080p: ' +
            'one with an Allwinner H3 manages 1280 × 720 at 20 Hz.'), problem, form, file),
        async load() {
            const answers = await Promise.allSettled(ports.all.filter(p => portWorks(p, 'video')).map(p => resolutionsOf(p.uuid)));
            lists = answers.map(a => a.value || []).filter(list => list.length);
            encoders = await api('GET', '/api/v1/webrtc/encoders').catch(() => []) || [];
            fill(await api('GET', '/api/v1/developer/machine'));
        }
    };
}

/* ------------------------------------------------------- factory reset */

const AGAIN_MS = 1500, OPEN_MS = 20000, OFF_MS = 40000;

// Covers the page while the host starts again or goes down
function coverPage(title, text) {
    const id = name => document.getElementById(name);
    setText(id('mtOverlayTitle'), title);
    setText(id('mtOverlayText'), text);
    id('mtOverlaySpinner').style.display = '';
    id('mtOverlayClose').style.display = 'none';
    id('mtPowerOverlay').style.display = '';
    return { text: now => setText(id('mtOverlayText'), now), done() { id('mtOverlaySpinner').style.display = 'none'; } };
}

// The host has a new certificate after that. The browser refuses it without a
// word until somebody accepts it, so a request cannot tell when the host is
// back, and the page goes there after a while anyway.
function waitForNewHost(url) {
    const cover = coverPage('Deleting everything…', 'DezKVM starts again as new, this takes a few seconds. Your browser may warn about its new certificate.');
    const started = Date.now();
    let away = false;
    const open = () => { window.location.href = url; };
    const look = () => {
        if (Date.now() - started > OPEN_MS) {
            cover.text('Opening ' + url + '. Load the page again if it does not come up.');
            open();
            return;
        }
        fetch('/login.html', { cache: 'no-store' }).then(() => { if (away) open(); else setTimeout(look, AGAIN_MS); },
            () => { away = true; setTimeout(look, AGAIN_MS); });
    };
    setTimeout(look, AGAIN_MS);
}

function waitForTheEnd() {
    const cover = coverPage('Deleting everything…', 'The host shuts down after that. Wait until its light stops blinking before you take out the SD card.');
    setTimeout(() => {
        cover.done();
        cover.text('The host should be off by now. Copy the SD card before you switch it on again, because it makes its new keys at the next start.');
    }, OFF_MS);
}

async function askForReset() {
    const { isos } = await api('GET', '/api/v1/iso/list').catch(() => ({})), images = isos || [];
    const size = images.reduce((sum, image) => sum + image.size, 0);
    const withImages = h('input', { type: 'checkbox', id: 'frImages' });
    const after = [['', 'Start again', 'The first one who opens the page then creates the new admin.'],
        ['off', 'Shut down', 'To copy the SD card. Every copy makes its own ID, certificate and SSH key when it starts.']].map(([value, name, note], i) => {
        const radio = h('input', { type: 'radio', name: 'frAfter', value, id: 'frAfter' + i, checked: !i });
        return { radio, el: h('label', { class: 'fr-choice', for: radio.id }, radio, h('span', null, name, h('small', null, note))) };
    });
    const password = h('input', { type: 'password', id: 'frPassword', autocomplete: 'current-password', oninput: draw });
    const word = h('input', { type: 'text', id: 'frWord', autocomplete: 'off', spellcheck: 'false', oninput: draw });
    const go = h('button', { class: 'ui red button', type: 'submit', disabled: true }, 'Delete everything');
    function draw() { go.disabled = !password.value || word.value.trim() !== RESET_WORD; }
    const title = 'Factory reset of ' + (host.name || 'this host');
    const box = h('form', { class: 'ui small modal fr-box', role: 'alertdialog', 'aria-label': title },
        h('div', { class: 'header' }, title),
        h('div', { class: 'content hs-form' },
            h('ul', { class: 'dv-points' },
                h('li', null, 'Deletes all settings, users, tokens, API keys, webhooks, known servers, the activity, and the certificate and SSH key of this host.'),
                h('li', null, 'Nobody can bring this back. ', h('a', { href: '/api/v1/settings/backup', download: '' }, 'Download a backup'), ' first if you may need it.'),
                h('li', null, 'The defaults of this machine, the files on the USB drives and the operating system with its network settings stay.')),
            h('label', { class: 'fr-choice', for: 'frImages' }, withImages, h('span', null, 'Delete the disk images too',
                h('small', null, images.length ? images.length + (images.length === 1 ? ' image, ' : ' images, ') + formatBytes(size) : 'There are none right now.'))),
            h('div', { class: 'mt-field-label' }, 'After that'), after.map(a => a.el),
            h('label', { class: 'mt-field-label', for: 'frPassword' }, 'Your password'), password,
            h('label', { class: 'mt-field-label', for: 'frWord' }, 'Type ' + RESET_WORD + ' to go on'), word,
            h('div', { class: 'mt-error', role: 'alert' })),
        h('div', { class: 'actions' }, h('button', { class: 'ui basic button cancel', type: 'button' }, 'Cancel'), go));
    withImages.disabled = !images.length;
    submitting(box, async () => {
        const off = after[1].radio.checked;
        const ownPort = (Number(window.location.port) || 443) === host.port; // not behind a reverse proxy
        const answer = await api('POST', '/api/v1/developer/factory-reset', { password: password.value, confirm: word.value.trim(), images: withImages.checked, shut_down: off });
        closeModal(box);
        const url = new URL('/', window.location.href);
        if (ownPort) url.port = String(answer.port);
        if (off) waitForTheEnd(); else waitForNewHost(url.href);
    });
    openModal(box, { onHidden: () => setTimeout(() => box.remove()) });
}

export const newFactoryReset = () => part('Factory reset', h('p', { class: 'v-note' },
    'Deletes everything that DezKVM stored on this host, before you give it away or copy its SD card. Only the defaults of this machine stay.'),
    button('Factory reset…', askForReset, 'danger'));
