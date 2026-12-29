/*
    file-viewer.js — opens a file of the USB drive over the file list

    Films and music have a player (player.js), pictures a viewer (picture.js),
    PDF files that of the browser. See mod/dezkvm/storage/view.go for what the
    host sends as what. Everything else is opened as text if it is one, see
    file-text.js. The page around it is tools/file-transfer.html.
*/
import { h, show, setText, formatBytes, api, toast } from './util.js';
import { icon } from './icons.js';
import { openText } from './file-text.js';
import { FilmPlayer, MusicPlayer } from './player.js';
import { PictureViewer } from './picture.js';

const KINDS = [
    ['picture', 'png apng gif webp avif jpg jpeg jpe jfif bmp ico svg jxl tif tiff heic heif'],
    ['film', 'mp4 m4v mov 3gp webm mkv ogv'],
    ['sound', 'mp3 mp2 m4a aac flac wav ogg oga opus weba aif aiff'],
    ['pdf', 'pdf']
];
const KIND_OF = new Map(KINDS.flatMap(([kind, list]) => list.split(' ').map(ext => [ext, kind])));

const kindOf = name => KIND_OF.get(extensionOf(name));
export const extensionOf = name => name.includes('.') ? name.split('.').pop().toLowerCase() : '';
const folderOf = path => path.slice(0, path.lastIndexOf('/')) || '/';
const join = (folder, name) => (folder === '/' ? '' : folder) + '/' + name;

// As in the file list
const dateOf = text => {
    const date = new Date(text), two = n => String(n).padStart(2, '0');
    return isNaN(date) || date.getFullYear() < 1980 ? '' : date.getFullYear() + '/' + two(date.getMonth() + 1) + '/' + two(date.getDate()) + ' ' + two(date.getHours()) + ':' + two(date.getMinutes());
};

export const toolButton = (name, title, onclick) =>
    h('button', { class: 'fv-btn', type: 'button', title, 'aria-label': title, onclick }, icon(name, 16));

/*
    page: {
        api        the address of the drive, /api/v1/storage/…
        shown(name, folder)  another file is open now
        go(folder)           show this folder in the list
    }
    files are the entries of the folder in the order of the list.
*/
export class FileViewer {
    constructor(page) {
        this.page = page;
        this.trail = []; // the documents whose links were followed
        this.name = h('b');
        this.about = h('small');
        this.icon = h('span', { class: 'fv-icon' });
        this.back = toolButton('left', 'Back to the last document', () => this.goBack());
        this.previous = toolButton('left', 'Previous file', () => this.step(-1));
        this.next = toolButton('right', 'Next file', () => this.step(1));
        this.place = h('span', { class: 'fv-place' });
        this.tab = h('a', { class: 'fv-btn', target: '_blank', rel: 'noopener', title: 'Open in a new tab', 'aria-label': 'Open in a new tab' }, icon('newtab', 16));
        this.save = h('a', { class: 'fv-btn', title: 'Download', 'aria-label': 'Download' }, icon('download', 16));
        this.modes = h('div', { class: 'fv-modes', role: 'group', 'aria-label': 'Show as' });
        this.tools = h('div', { class: 'fv-tools' });
        this.bar = h('div', { class: 'fv-bar' }, this.modes, this.tools);
        this.body = h('div', { class: 'fv-body' });
        this.foot = h('div', { class: 'fv-foot' });
        this.el = h('div', { class: 'fv', role: 'dialog', 'aria-modal': 'true', tabindex: '-1' },
            h('header', null, this.back, this.icon, h('div', { class: 'fv-name' }, this.name, this.about),
                h('div', { class: 'fv-steps' }, this.previous, this.place, this.next),
                this.tab, this.save, toolButton('close', 'Close', () => this.close())),
            this.bar, this.body, this.foot);
        this.onKey = e => this.key(e);
    }

    get open() { return this.el.isConnected; }

    start(files, folder, name) {
        this.trail = [];
        this.before = document.activeElement;
        document.body.append(this.el);
        document.addEventListener('keydown', this.onKey, true);
        this.list(files, folder);
        this.load(this.files.find(f => f.name === name) || { name });
    }

    close() {
        if (!this.open) return;
        this.fullScreen(false);
        this.leave();
        this.slides = 0; // seconds for a picture, picture.js
        this.el.remove();
        document.removeEventListener('keydown', this.onKey, true);
        if (this.before && this.before.isConnected) this.before.focus({ preventScroll: true });
    }

    /* ------------------------------------------------- which file */

    list(files, folder) {
        this.files = files.filter(f => !f.is_dir);
        this.folder = folder;
        this.kinds = new Map();
    }

    // The files of the folder that the same player shows. The list stays the
    // same one as long as the folder does.
    alike() {
        const kind = kindOf(this.file.name);
        if (!this.kinds.has(kind)) this.kinds.set(kind, this.files.includes(this.file) ? this.files.filter(f => kindOf(f.name) === kind) : [this.file]);
        return this.kinds.get(kind);
    }

    step(by) {
        const to = this.files[this.files.indexOf(this.file) + by];
        if (to) this.load(to);
    }

    goBack() {
        const last = this.trail.pop();
        if (!last) return;
        this.list(last.files, last.folder);
        this.load(last.file);
    }

    // Opens what a link in a document leads to: a file or a folder
    async follow(path) {
        const from = { files: this.files, folder: this.folder, file: this.file }, folder = folderOf(path), name = path.slice(path.lastIndexOf('/') + 1);
        if (!name) { this.close(); this.page.go(folder); return; }
        const files = await api('GET', this.page.api + '/files?path=' + encodeURIComponent(folder)) || [], entry = files.find(f => f.name === name);
        if (!entry) throw new Error('“' + name + '” is not in this folder.');
        if (entry.is_dir) { this.close(); this.page.go(path); return; }
        if (!this.open || this.file !== from.file) return;
        this.trail.push(from);
        if (folder !== this.folder) this.list(files, folder);
        this.load(this.files.find(f => f.name === name) || entry);
    }

    address(path) { return this.page.api + '/view?path=' + encodeURIComponent(path); }
    addressOf(file) { return this.address(join(this.folder, file.name)); }

    // The small picture of a file, the same address as in the list
    thumb(file) {
        return this.page.api + '/thumb?path=' + encodeURIComponent(join(this.folder, file.name)) + (file.mod_time ? '&v=' + encodeURIComponent(file.mod_time) : '');
    }

    // The bytes of a file of this folder, or a part of them
    async read(file, from, to) {
        const part = from !== undefined, resp = await fetch(this.addressOf(file), { headers: part ? { Range: 'bytes=' + from + '-' + (to - 1) } : {}, signal: this.ended.signal });
        if (!resp.ok) throw new Error((await resp.text()).trim() || 'The file cannot be read.');
        const bytes = new Uint8Array(await resp.arrayBuffer());
        return part && resp.status === 200 ? bytes.subarray(from, to) : bytes;
    }

    // kind is that of the player for the next file
    leave(kind) {
        if (this.ended) this.ended.abort();
        this.ended = new AbortController();
        this.foot.replaceChildren();
        show(this.foot, false);
        if (this.player && this.player.kind === kind) return;
        this.stopPlayer();
        for (const part of [this.modes, this.tools, this.body]) part.replaceChildren();
        this.body.className = 'fv-body';
        show(this.bar, false);
    }

    load(file) {
        const at = this.files.indexOf(file), extension = extensionOf(file.name), kind = KIND_OF.get(extension);
        this.leave(kind);
        if (kind !== 'picture') this.slides = 0;
        if (!['picture', 'film', 'sound'].includes(kind)) this.fullScreen(false);
        this.file = file;
        this.path = join(this.folder, file.name);
        this.url = this.address(this.path);
        setText(this.name, file.name);
        this.name.title = this.path;
        this.icon.innerHTML = window.DezFileIcons.svg(file, 26);
        this.el.setAttribute('aria-label', file.name);
        setText(this.about, [file.size === undefined ? '' : formatBytes(file.size), dateOf(file.mod_time)].filter(Boolean).join(' · '));
        setText(this.place, at < 0 ? '' : (at + 1) + ' / ' + this.files.length);
        this.previous.disabled = at <= 0;
        this.next.disabled = at < 0 || at === this.files.length - 1;
        show(this.back, this.trail.length > 0);
        this.save.href = this.page.api + '/download?path=' + encodeURIComponent(this.path);
        this.save.setAttribute('download', file.name);
        this.tab.href = this.url;
        show(this.tab, kind === 'pdf' || (kind === 'picture' && extension !== 'svg'));
        this.page.shown(file.name, this.folder);
        this.el.focus({ preventScroll: true });
        this['show_' + (kind || 'text')](extension);
    }

    /* ------------------------------------------------------- parts */

    // Buttons to look at the same file in several ways: [[key, label, show]]
    offer(modes, first) {
        const pick = key => {
            this.turn = {};
            this.stopPlayer();
            for (const button of this.modes.children) button.setAttribute('aria-pressed', button.dataset.key === key);
            this.tools.replaceChildren();
            this.body.replaceChildren();
            this.body.className = 'fv-body';
            modes.find(m => m[0] === key)[2]();
            show(this.bar, this.modes.children.length > 0 || this.tools.children.length > 0);
        };
        this.modes.replaceChildren(...(modes.length < 2 ? [] : modes.map(([key, label]) =>
            h('button', { type: 'button', 'data-key': key, onclick: () => pick(key) }, label))));
        pick(first || modes[0][0]);
    }

    // Says why there is nothing to see, and offers what can be done instead
    message(title, text, ...actions) {
        this.stopPlayer();
        this.body.className = 'fv-body fv-middle';
        this.body.replaceChildren(h('div', { class: 'fv-message', role: 'status' },
            h('span', { class: 'fv-big' }), h('b', null, title), text && h('p', null, text), h('div', null, ...actions)));
        this.body.querySelector('.fv-big').innerHTML = window.DezFileIcons.svg(this.file, 72);
    }

    // A file that only another program can open
    unknown(title, text) {
        this.message(title, text, h('a', { class: 'fv-text-btn primary', href: this.save.href, download: this.file.name }, icon('download', 15), 'Download'));
    }

    unreadable(why) {
        this.message('This file cannot be read', why[0].toUpperCase() + why.slice(1).replace(/([^.!?])$/, '$1.'),
            h('button', { class: 'fv-text-btn', type: 'button', onclick: () => this.load(this.file) }, icon('refresh', 15), 'Try again'));
    }

    // The browser does not tell why it cannot show something. If the host
    // cannot send the file either, that is the reason.
    async failed(title, text) {
        const { signal } = this.ended;
        let why = '';
        try {
            const resp = await fetch(this.url, { headers: { Range: 'bytes=0-0' }, cache: 'no-store', signal });
            if (!resp.ok) why = (await resp.text()).trim() || 'The host answered with error ' + resp.status + '.';
        } catch {
            why = 'The host cannot be reached.';
        }
        if (signal.aborted) return;
        if (why) this.unreadable(why);
        else this.unknown(title, text);
    }

    /* ------------------------------------------------------- kinds */

    show_text(extension) { openText(this, extension); }

    show_pdf() {
        if (navigator.pdfViewerEnabled === false) {
            this.unknown('This browser does not show PDF files here', 'Save it to open it with a program.');
            return;
        }
        this.body.classList.add('fv-pdf');
        this.body.append(h('iframe', { src: this.url, title: this.file.name }));
    }

    show_film() { this.play(() => new FilmPlayer(this)); }
    show_sound() { this.play(() => new MusicPlayer(this)); }

    show_picture(extension) {
        if (extension !== 'svg') { this.play(() => new PictureViewer(this)); return; }
        this.offer([['picture', 'Picture', () => this.play(() => new PictureViewer(this, true))], ['source', 'Source', () => openText(this, extension)]]);
    }

    // The player stays for the next file of its kind
    play(make) {
        if (!this.player) {
            this.player = make();
            this.body.append(this.player.el);
        }
        this.player.take(this.file);
        this.player.el.focus({ preventScroll: true });
    }

    stopPlayer() {
        if (this.player) this.player.close();
        this.player = null;
    }

    // The players have the screen without the frame around them
    get isFull() { return document.fullscreenElement === this.body; }
    async fullScreen(on = !this.isFull) {
        try {
            if (on) await this.body.requestFullscreen();
            else if (this.isFull) await document.exitFullscreen();
        } catch { toast('The browser does not allow full screen here.', 'error'); }
    }

    note(text) {
        this.foot.replaceChildren(h('span', null, text));
        show(this.foot, true);
    }

    /* -------------------------------------------------------- keys */

    key(e) {
        const typing = e.target.matches && e.target.matches('input, textarea, select'), plain = !e.ctrlKey && !e.metaKey && !e.altKey;
        if (this.player && plain && !typing && this.player.key(e)) {
            // it was for the player
        } else if (e.key === 'Escape' && this.isFull) {
            this.fullScreen(false);
        } else if (e.key === 'Escape') {
            if (typing && e.target.value && e.target.type === 'search') return; // empties the field
            this.close();
        } else if ((e.key === 'ArrowLeft' || e.key === 'ArrowRight') && plain && !typing && !this.usesArrows(e.target)) {
            this.step(e.key === 'ArrowLeft' ? -1 : 1);
        } else if (e.key !== 'F5') {
            return; // the browser knows what to do
        }
        e.preventDefault();
        e.stopPropagation();
    }

    // What is wider than the window scrolls
    usesArrows(el) {
        for (; el && el !== this.el && el !== document.body; el = el.parentElement) {
            if (el.matches('svg, [data-arrows]') || el.scrollWidth > el.clientWidth + 1) return true;
        }
        return false;
    }
}
