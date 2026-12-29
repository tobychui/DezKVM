/*
    library.js — the images on the host: the list with uploads, and writing
    one of them to a USB drive

    newLibrary() is used by the page and by the drive panel of the viewer.
*/
import { h, api, setText, show, toast, toastError, confirmBox, openModal, closeModal, submitting, copyText, formatBytes } from './util.js';
import { icon } from './icons.js';
import { live } from './live.js';
import { account, ports, isOff } from './ports.js';
import { uploads, uploadText } from './uploads.js';
import { describeImage, systemLogo } from './systems.js';
import { withComputer, withKVM, switchDrive } from './drives.js';

const SEARCH_FROM = 8; // images
const TYPES = '.iso,.img';
// What the host found out about an image, see mod/winusb
const WINDOWS = {
    windows: ['Windows Setup, for computers with UEFI', 'This is a disc of Windows Setup. Its files go onto a FAT32 partition, so that computers with UEFI start from the drive.'],
    'old-windows': ['Not possible, this Windows starts only without UEFI', 'This version of Windows has no files to start in UEFI mode. A USB drive that is made here would not start it.']
};

/* --------------------------------------------------- what the host has */

const stored = { images: [], uploads: [], free: 0, total: 0, loaded: false };
const listeners = new Set();
let visible = 0, outdated = true, timer = 0;

async function load() {
    outdated = false;
    try {
        const list = await api('GET', '/api/v1/iso/list');
        Object.assign(stored, { images: list.isos || [], uploads: list.uploads || [], free: list.free_b, total: list.total_b, loaded: true });
        listeners.forEach(fn => fn());
    } catch (err) { toastError(err); }
}
function refresh() {
    outdated = true;
    clearTimeout(timer);
    if (visible) timer = setTimeout(load, 200);
}
live.on('library', refresh);
live.on('hello', refresh);

/* ------------------------------------------------------- adding images */

const isImage = file => /\.(iso|img)$/i.test(file.name);

function chooseFiles(multiple, use) {
    const input = h('input', { type: 'file', accept: TYPES, multiple, onchange: () => use([...input.files]) });
    input.click();
}

async function addFiles(files) {
    for (const file of files) {
        if (!isImage(file)) { toast(file.name + ' is not an image. Only .iso and .img files can be added.', 'warning', 6000); continue; }
        if (!file.size) { toast(file.name + ' is empty.', 'warning'); continue; }
        if (uploads.all.some(u => u.to === 'library' && u.name === file.name && !u.over)) { toast(file.name + ' is being uploaded already.', 'warning'); continue; }
        // It goes on where it stopped, also when that was another day
        const begun = stored.uploads.find(u => u.name === file.name && u.size === file.size && !u.active && !uploads.find(u.id));
        if (begun) { uploads.add(file, { id: begun.id }); continue; }
        const replace = stored.images.some(i => i.name === file.name);
        if (replace && !await confirmBox({ title: 'Replace the image?', action: 'Replace', danger: true,
            text: 'There is an image named ' + file.name + ' already. It stays until the new one is complete.' })) continue;
        uploads.add(file, { replace });
    }
}

function goOn(begun) {
    chooseFiles(false, ([file]) => {
        if (!file) return;
        if (file.size !== begun.size) { toast('This is another file. The upload needs one with ' + begun.size.toLocaleString('en-GB') + ' bytes.', 'error'); return; }
        uploads.add(file, { id: begun.id });
    });
}

/* ------------------------------------------------------- upload cards */

const percent = (part, all) => Math.floor(part / all * 100) + '%';
const day = date => new Date(date).toLocaleDateString('en-GB', { day: 'numeric', month: 'short', year: 'numeric' });

async function deleteUpload(name, action) {
    if (!await confirmBox({ title: 'Delete the unfinished upload?', action: 'Delete', danger: true, text: 'What has arrived of ' + name + ' is deleted.' })) return;
    try { await action(); } catch (err) { if (err.status !== 404) toastError(err); }
}

function iconButton(name, title, onclick) {
    return h('button', { class: 'v-icon-btn', title, 'aria-label': title, onclick }, icon(name, 15));
}

// An upload of this window
function newUploadCard(upload) {
    const name = h('b'), text = h('p', { role: 'status' }), bar = h('progress', { max: 1 });
    const pause = iconButton('pause', 'Pause', () => upload.pause()), play = iconButton('play', 'Go on', () => upload.resume());
    const end = iconButton('close', 'Cancel', () => {
        if (!upload.started || upload.state === 'done') upload.cancel(); else deleteUpload(upload.name, () => upload.cancel());
    });
    return {
        el: h('div', { class: 'job lib-upload' }, systemLogo(describeImage(upload.name).system), h('div', null, name, bar, text), pause, play, end),
        update() {
            const { state } = upload;
            setText(name, upload.name + (upload.port ? ' → ' + (ports.find(upload.port) || {}).name : ''));
            setText(text, uploadText(upload));
            if (['connecting', 'waiting'].includes(state) && !upload.done) bar.removeAttribute('value'); else bar.value = upload.done / upload.size;
            show(bar, state !== 'failed' && state !== 'waiting');
            this.el.classList.toggle('bad', state === 'failed');
            show(pause, ['connecting', 'comparing', 'sending', 'lost', 'waiting'].includes(state) && !upload.port);
            show(play, state === 'paused' || state === 'failed');
            show(end, !upload.port);
        }
    };
}

// One that waits for its file, or belongs to another window
function newBegunCard(id) {
    let begun = null;
    const name = h('b'), text = h('p'), bar = h('progress', { max: 1 });
    const choose = h('button', { class: 'v-btn small', onclick: () => goOn(begun) }, 'Choose the file');
    const end = iconButton('trash', 'Delete', () => deleteUpload(begun.name, () => api('DELETE', '/api/v1/iso/uploads/' + id)));
    const logo = h('span');
    return {
        el: h('div', { class: 'job lib-upload' }, logo, h('div', null, name, bar, text), choose, end),
        update(now) {
            if (!begun) logo.replaceWith(systemLogo(describeImage(now.name).system));
            begun = now;
            setText(name, now.name);
            bar.value = now.have / now.size;
            show(bar, !now.active);
            show(choose, !now.active);
            setText(text, now.active ? 'Is being uploaded in another window' + (now.user && now.user !== account.name ? ' by ' + now.user : '')
                : percent(now.have, now.size) + ' of ' + formatBytes(now.size) + ' is here. Choose the same file again to go on. It is kept until ' + day(now.until) + '.');
        }
    };
}

/* ------------------------------------------------------------- dialogs */

function openForm(title, action, content, run) {
    const error = h('div', { class: 'mt-error', role: 'alert' });
    const button = h('button', { class: 'ui primary button', type: 'submit' }, action);
    const box = h('form', { class: 'ui small modal', role: 'dialog', 'aria-label': title }, h('div', { class: 'header' }, title),
        h('div', { class: 'content hs-form' }, content, error),
        h('div', { class: 'actions' }, h('button', { class: 'ui basic button cancel', type: 'button' }, 'Cancel'), button));
    submitting(box, async () => { await run(); closeModal(box); });
    return { box, button, open: onHidden => openModal(box, { onHidden: () => { if (onHidden) onHidden(); setTimeout(() => box.remove()); } }) };
}

function rename(image) {
    const name = h('input', { type: 'text', id: 'libName', value: image.name, autocomplete: 'off', spellcheck: 'false', required: true });
    openForm('Rename the image', 'Rename', [h('label', { class: 'mt-field-label', for: 'libName' }, 'File name'), name],
        () => (name.value === image.name ? null : api('POST', '/api/v1/iso/rename', { name: image.name, new_name: name.value }))).open();
    name.setSelectionRange(0, image.name.lastIndexOf('.'));
}

async function remove(image) {
    if (!await confirmBox({ title: 'Delete the image?', action: 'Delete', danger: true, text: image.name + ' is deleted from the KVM host.' })) return;
    try { await api('DELETE', '/api/v1/iso/delete?name=' + encodeURIComponent(image.name)); } catch (err) { toastError(err); }
}

function details(image) {
    const fact = (name, value) => value && h('div', { class: 'fact' }, h('dt', null, name), h('dd', null, value));
    const verdict = h('p', { class: 'lib-verdict', role: 'status' });
    const other = h('input', { type: 'text', id: 'libSum', autocomplete: 'off', spellcheck: 'false', placeholder: 'Paste the SHA-256 from the download page', oninput: () => {
        // The lines of SHA256SUMS files have the name behind it
        const text = other.value.trim().toLowerCase(), sum = (text.match(/\b[0-9a-f]{64}\b/) || [''])[0];
        const good = sum === image.sha256;
        setText(verdict, !text ? '' : !sum ? 'A SHA-256 has 64 characters from 0 to 9 and a to f.' : good ? 'It is the same, the image is the original.' : 'It is different. This is not the same file.');
        verdict.className = 'lib-verdict' + (sum ? good ? ' good' : ' bad' : '');
    } });
    const box = h('div', { class: 'ui small modal', role: 'dialog', 'aria-label': 'Details' }, h('div', { class: 'header' }, 'Details'),
        h('div', { class: 'content hs-form' }, imageHead(image),
            h('dl', { class: 'facts' }, fact('Size', formatBytes(image.size) + ' (' + image.size.toLocaleString('en-GB') + ' bytes)'), fact('Added', new Date(image.mod_time).toLocaleString('en-GB', { dateStyle: 'medium', timeStyle: 'short' })), fact('Added by', image.user), fact('On a USB drive', (WINDOWS[image.kind] || [])[0])),
            h('span', { class: 'mt-field-label' }, 'SHA-256'),
            image.sha256 ? [h('div', { class: 'lib-sum' }, h('code', null, image.sha256), h('button', { class: 'ui basic mini button', type: 'button', onclick: () => copyText(image.sha256).then(() => toast('Copied'), toastError) }, 'Copy')),
                h('label', { class: 'mt-field-label', for: 'libSum' }, 'Compare'), other, verdict]
                : h('small', null, 'Not known. The host calculates it for images that are uploaded in this page.')),
        h('div', { class: 'actions' }, h('button', { class: 'ui primary button approve', type: 'button' }, 'Close')));
    openModal(box, { onHidden: () => setTimeout(() => box.remove()) });
}

function imageHead(image) {
    const known = describeImage(image.name, image.kind);
    return h('div', { class: 'lib-head' }, systemLogo(known.system), h('div', null, h('b', null, known.title), h('small', null, image.name + ' · ' + formatBytes(image.size))));
}

// What is in the way of writing to the drive of a port, '' if nothing is
function driveProblem(port) {
    if (port.state === 'disconnected') return 'The port unit is not connected';
    if (isOff(port, 'drive')) return 'The USB drive is switched off in the port settings';
    if (!port.parts.drive) return 'No USB drive';
    if (port.drive_job) return 'Busy: ' + port.drive_job;
    if (port.receiving) return 'Files are being uploaded to it';
    if (withComputer(port)) return account.may('files', port.uuid) ? '' : 'The computer has the drive, and you may not switch it';
    if (withKVM(port) && port.storage_device) return '';
    return port.parts.drive.reason ? port.parts.drive.reason[0].toUpperCase() + port.parts.drive.reason.slice(1) : 'The drive is not ready';
}

// Writes an image of the library, or a file of this computer, to the drive of
// a port. uuid is '' to choose one.
function writeToDrive(image, uuid, file) {
    const rows = h('div', { class: 'lib-ports', role: 'radiogroup', 'aria-label': 'Port' });
    const note = h('p', { class: 'note warn', role: 'status' });
    const about = (WINDOWS[image.kind] || [])[1], impossible = image.kind === 'old-windows';
    let chosen = uuid, shown = '';
    const usable = () => (uuid ? [ports.find(uuid)] : ports.all).filter(p => p && account.may('power', p.uuid));
    const form = openForm('Write to a USB drive', 'Erase and write', [imageHead(image), about && h('p', { class: 'note' + (impossible ? '' : ' info') }, about),
        impossible ? [] : [h('span', { class: 'mt-field-label' }, 'Drive of'), rows, note]], async () => {
        const port = ports.find(chosen);
        if (!port) throw new Error('Choose a port.');
        if (withComputer(port)) await switchDrive(chosen, 'kvm');
        if (file) uploads.add(file, { to: 'image', port: chosen });
        else await api('POST', '/api/v1/storage/' + chosen + '/isowrite', { iso_name: image.name });
    });
    function draw() {
        const list = usable();
        const free = list.filter(p => !driveProblem(p));
        if (!uuid && !chosen && free.length === 1) chosen = free[0].uuid;
        const key = JSON.stringify(list.map(p => [p.uuid, p.name, driveProblem(p), withComputer(p)]));
        if (key !== shown) {
            shown = key;
            rows.replaceChildren(...list.map(p => {
                const problem = driveProblem(p);
                return h('label', { class: 'lib-port' + (problem ? ' off' : '') },
                    h('input', { type: 'radio', name: 'libPort', value: p.uuid, disabled: !!problem, checked: p.uuid === chosen && !problem, onchange: () => { chosen = p.uuid; draw(); } }),
                    h('span', null, h('b', null, p.name), h('small', null, problem || (withComputer(p) ? 'The computer has the drive' : 'The KVM has the drive'))));
            }));
            if (!list.length) rows.replaceChildren(h('small', null, 'There is no port that you may use for this.'));
        }
        const port = free.find(p => p.uuid === chosen);
        setText(note, port && withComputer(port) ? 'Eject the drive on the computer first. The KVM takes it when you continue. Everything on it is erased.' : 'Everything on the drive is erased.');
        form.button.disabled = !port || impossible;
    }
    const unfollow = ports.onChange(draw);
    form.button.classList.replace('primary', 'red');
    draw();
    form.open(unfollow);
}

const writeFile = uuid => chooseFiles(false, ([file]) => {
    if (!file) return;
    if (!isImage(file)) toast('Only .iso and .img files can be written.', 'warning'); else writeToDrive(file, uuid, file);
});

/* ---------------------------------------------------------------- rows */

// A menu at a button, like the one of a program
function openMenu(button, entries) {
    const close = () => { menu.remove(); button.setAttribute('aria-expanded', 'false'); document.removeEventListener('pointerdown', outside, true); window.removeEventListener('scroll', close, true); window.removeEventListener('resize', close); };
    const outside = e => { if (!menu.contains(e.target)) close(); };
    const menu = h('div', { class: 'v-box v-menu lib-menu', role: 'menu', onkeydown: e => {
        const items = [...menu.querySelectorAll('.v-menu-item')], at = items.indexOf(document.activeElement);
        if (e.key === 'Escape' || e.key === 'Tab') { e.stopPropagation(); e.preventDefault(); close(); button.focus(); }
        if (e.key === 'ArrowDown' || e.key === 'ArrowUp') { e.preventDefault(); items[(at + (e.key === 'ArrowDown' ? 1 : items.length - 1)) % items.length].focus(); }
    } }, entries.map(([symbol, text, run]) => h('button', { class: 'v-menu-item', role: 'menuitem', onclick: () => { close(); run(); } }, icon(symbol, 16), text)));
    button.closest('#shell, #viewer').append(menu);
    const at = button.getBoundingClientRect(), size = menu.getBoundingClientRect();
    menu.style.left = Math.max(8, at.right - size.width) + 'px';
    menu.style.top = (at.bottom + 4 + size.height > window.innerHeight - 8 ? at.top - 4 - size.height : at.bottom + 4) + 'px';
    button.setAttribute('aria-expanded', 'true');
    document.addEventListener('pointerdown', outside, true);
    window.addEventListener('scroll', close, true);
    window.addEventListener('resize', close);
    menu.firstElementChild.focus();
}

function newRow(image, uuid) {
    const known = describeImage(image.name, image.kind);
    const more = h('button', { class: 'v-icon-btn', title: 'More', 'aria-label': 'More for ' + image.name, 'aria-haspopup': 'menu', 'aria-expanded': 'false', onclick: () => openMenu(more, [
        ['info', 'Details', () => details(image)],
        ['download', 'Download', () => { window.location.href = '/api/v1/iso/download?name=' + encodeURIComponent(image.name); }],
        ['pencil', 'Rename', () => rename(image)],
        ['trash', 'Delete', () => remove(image)]
    ]) }, icon('more', 17));
    return h('div', { class: 'lib-row' }, systemLogo(known.system),
        h('div', { class: 'lib-name' }, h('div', null, h('b', null, known.title), known.tags.map(tag => h('span', { class: 'v-tag' }, tag))),
            h('small', null, known.title === image.name ? '' : image.name, h('span', { class: 'lib-short' }, formatBytes(image.size) + ' · ' + day(image.mod_time)))),
        h('span', { class: 'lib-size' }, formatBytes(image.size)), h('span', { class: 'lib-day' }, day(image.mod_time)),
        h('button', { class: 'v-btn', title: 'Write to a USB drive', onclick: () => writeToDrive(image, uuid) }, icon('usb', 15), h('span', null, 'Write to USB')), more);
}

/* ------------------------------------------------------------- the view */

// uuid is the port whose drive is written, '' to choose one every time. drop
// is the element that takes dropped files.
export function newLibrary(uuid = '', drop = null) {
    const summary = h('span'), space = h('span'), used = h('span'), meter = h('div', { class: 'mt-meter' }, used);
    const search = h('input', { type: 'text', class: 'lib-search', placeholder: 'Search', 'aria-label': 'Search', oninput: () => { shown = ''; drawRows(); } });
    const cards = h('div', { class: 'jobs lib-uploads', hidden: true }), rows = h('div', { class: 'lib-rows' });
    const nothing = h('p', { class: 'v-note', hidden: true }, 'No image fits to this search.');
    const empty = h('div', { class: 'lib-empty', hidden: true }, h('span', { class: 'lib-empty-icon' }, icon('disc', 34)),
        h('b', null, 'No images yet'), h('p', null, 'Drop .iso or .img files here. The host keeps them and can write them to the USB drive of any port, to install a system on the computer.'),
        h('button', { class: 'v-btn primary', onclick: choose }, 'Choose files'));
    const el = h('div', { class: 'lib' }, h('div', { class: 'lib-top' }, h('div', { class: 'lib-space mt-root' }, h('div', null, summary, space), meter), search), cards, rows, nothing, empty);
    const known = new Map(); // id of an upload -> its card
    let shown = '', on = false;

    function choose() { chooseFiles(true, addFiles); }

    function drawRows() {
        const key = JSON.stringify(stored.images);
        const { images } = stored;
        const words = search.value.trim().toLowerCase().split(/\s+/);
        show(search, images.length >= SEARCH_FROM);
        const wanted = images.filter(i => search.hidden || words.every(w => (i.name + ' ' + describeImage(i.name, i.kind).title).toLowerCase().includes(w)));
        if (key !== shown) { shown = key; rows.replaceChildren(...wanted.map(i => newRow(i, uuid))); }
        show(rows, wanted.length > 0);
        show(nothing, images.length > 0 && !wanted.length);
        setText(summary, images.length + (images.length === 1 ? ' image · ' : ' images · ') + formatBytes(images.reduce((sum, i) => sum + i.size, 0)));
        setText(space, formatBytes(stored.free) + ' of ' + formatBytes(stored.total) + ' free');
        const full = stored.total ? 1 - stored.free / stored.total : 0;
        used.style.width = full * 100 + '%';
        meter.className = 'mt-meter' + (full > 0.95 ? ' critical' : full > 0.85 ? ' warning' : '');
    }

    function drawCards() {
        // The job of a drive shows its progress, so only problems are shown
        const mine = uploads.all.filter(u => u.to === 'library' || u.to === 'image' && u.state === 'lost');
        const now = [...mine.map(u => [u.id + (u.port && 'p'), u, newUploadCard]),
            ...stored.uploads.filter(b => !uploads.find(b.id)).map(b => ['b' + b.id, b, () => newBegunCard(b.id)])];
        for (const [id, card] of known) if (!now.some(([other]) => other === id)) { card.el.remove(); known.delete(id); }
        now.forEach(([id, item, build], index) => {
            if (!known.has(id)) known.set(id, build(item));
            const card = known.get(id);
            card.update(item);
            if (cards.children[index] !== card.el) cards.insertBefore(card.el, cards.children[index] || null);
        });
        show(cards, now.length > 0);
        show(empty, stored.loaded && !stored.images.length && !now.length);
    }
    const draw = () => { if (on && stored.loaded) { drawRows(); drawCards(); } };
    const unfollow = [uploads.onChange(draw), () => listeners.delete(draw)];
    listeners.add(draw);

    if (drop) {
        const files = e => [...(e.dataTransfer.types || [])].includes('Files');
        let inside = 0;
        const mark = () => drop.classList.toggle('lib-drop', inside > 0);
        drop.addEventListener('dragenter', e => { if (files(e)) { e.preventDefault(); inside++; mark(); } });
        drop.addEventListener('dragover', e => { if (files(e)) e.preventDefault(); });
        drop.addEventListener('dragleave', e => { if (files(e)) { inside = Math.max(0, inside - 1); mark(); } });
        drop.addEventListener('drop', e => { if (files(e)) { e.preventDefault(); inside = 0; mark(); addFiles([...e.dataTransfer.files]); } });
    }
    return {
        el, choose, writeFile: () => writeFile(uuid),
        setVisible(now) {
            if (now === on) return;
            on = now;
            visible += on ? 1 : -1;
            if (on) { draw(); if (outdated) load(); }
        },
        close() { this.setVisible(false); unfollow.forEach(fn => fn()); }
    };
}
