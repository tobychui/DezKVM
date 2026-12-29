/*
    player.js — the players for films and music of the file viewer

    A player stays when the next file of its kind is opened, so full screen,
    volume and speed stay as they are. The browser decodes, everything that is
    seen and pressed is here. Styles: css/player.css

    Keys: space or K play, arrows 5 seconds and volume, J and L 10 seconds,
    0 to 9 a tenth of the length, N and P the next and the previous one,
    M mute, R repeat, S shuffle, C subtitles, F full screen, < and > the speed
*/
import { h, show, setText, store, clamp, download, toast, toastError } from './util.js';
import { icon } from './icons.js';
import { timeText, control, change, downloadLink, newSlider, Menu, choices, hideWhenIdle } from './player-parts.js';
import { parseSubtitles, subtitlesOf, textAt } from './subtitles.js';
import { songTags } from './song-tags.js';
import { guessEncoding } from './file-text.js';

const SPEEDS = [0.5, 0.75, 1, 1.25, 1.5, 2];
const REPEAT = { off: 'Repeat is off', all: 'Repeats the folder', one: 'Repeats this one' };
const AGAIN_S = 3;           // "previous" starts a song again after this time
const SUBTITLES_MAX = 4 << 20;

const bare = name => name.replace(/\.[^.]*$/, '');

class Player {
    constructor(viewer, kind, media) {
        Object.assign(this, { viewer, kind, media, pending: null });
        this.repeat = store.get('dezkvm.player.repeat.' + kind, 'off') in REPEAT ? store.get('dezkvm.player.repeat.' + kind, 'off') : 'off';
        this.el = h('div', { class: 'mp mp-' + kind, tabindex: '-1', role: 'group', 'aria-label': kind === 'film' ? 'Film' : 'Music' });
        media.volume = clamp(Number(store.get('dezkvm.player.volume', '1')) || 0, 0, 1);
        media.muted = store.flag('dezkvm.player.muted', false);

        this.playButton = control('play', 'Play', 'Space', () => this.toggle(), 'mp-play');
        this.previous = control('previous', 'Previous', 'P', () => this.step(-1));
        this.next = control('next', 'Next', 'N', () => this.step(1));
        this.repeatButton = control('repeat', REPEAT.off, 'R', () => this.changeRepeat());
        this.muteButton = control('sound', 'Mute', 'M', () => this.mute());
        this.full = control('full', 'Full screen', 'F', () => this.fullScreen(), 'mp-full');
        this.save = downloadLink(viewer);
        this.pace = h('button', { class: 'mp-btn mp-pace', type: 'button', title: 'Normal speed', hidden: true, onclick: () => { this.setSpeed(1); this.el.focus({ preventScroll: true }); } });
        this.position = h('span', { class: 'mp-time' });
        this.length = h('span', { class: 'mp-time' });
        this.line = newSlider('Position', { pick: (part, done) => this.wind(part * media.duration, done), tip: part => media.duration > 0 && Number.isFinite(media.duration) ? timeText(part * media.duration) : '' });
        this.volume = newSlider('Volume', { pick: part => this.setVolume(part), tip: part => Math.round(part * 100) + ' %' });
        this.volume.el.classList.add('mp-volume');

        const on = (types, fn) => types.split(' ').forEach(type => media.addEventListener(type, fn));
        on('play pause ended seeked durationchange loadedmetadata progress timeupdate', () => this.draw());
        on('volumechange', () => this.drawVolume());
        on('ratechange', () => { setText(this.pace, media.playbackRate + '×'); show(this.pace, media.playbackRate !== 1); });
        on('play', () => this.tick());
        on('waiting seeking', () => this.el.classList.add('waiting'));
        on('playing canplay seeked pause error', () => this.el.classList.remove('waiting'));
        on('seeked', () => { if (this.pending !== null) this.wind(this.pending, true); });
        on('ended', () => this.ended());
        on('timeupdate', () => this.pauseUnseen());
        on('error', () => { if (media.getAttribute('src') && this.el.isConnected) this.fails(); });
        this.onFull = () => { this.drawFull(); if (this.idle) this.idle.wake(); };
        document.addEventListener('fullscreenchange', this.onFull);
        this.drawVolume();
        this.drawRepeat();
        show(this.full, document.fullscreenEnabled || !!media.webkitEnterFullscreen);
    }

    /* --------------------------------------------------------- files */

    // All files of the kind in the folder, in the order they are played
    order() { return this.viewer.alike(); }

    take(file) {
        const { media } = this, speed = media.playbackRate;
        this.file = file;
        this.pending = null;
        this.save.set();
        const several = this.viewer.alike().length > 1;
        show(this.previous, several);
        show(this.next, several);
        media.src = this.viewer.url;
        media.defaultPlaybackRate = media.playbackRate = speed;
        this.play();
        this.draw();
        this.tell({ title: bare(file.name) });
    }

    // The keys of the keyboard and the lock screen of a phone
    tell(about) {
        const session = navigator.mediaSession;
        if (!session || !window.MediaMetadata) return;
        session.metadata = new MediaMetadata({ ...about, artwork: [{ src: this.viewer.thumb(this.file) }] });
        const several = this.viewer.alike().length > 1;
        for (const [name, fn] of [['play', () => this.play()], ['pause', () => this.media.pause()], ['previoustrack', several ? () => this.step(-1) : null], ['nexttrack', several ? () => this.step(1) : null]]) {
            try { session.setActionHandler(name, fn); } catch { /* not in this browser */ }
        }
    }

    close() {
        const { media } = this;
        this.media.pause();
        // Or the browser would go on loading it
        media.removeAttribute('src');
        media.load();
        document.removeEventListener('fullscreenchange', this.onFull);
        if (this.menus) this.menus.forEach(menu => menu.close());
        if (this.idle) this.idle.stop();
        if (navigator.mediaSession) {
            navigator.mediaSession.metadata = null;
            for (const name of ['play', 'pause', 'previoustrack', 'nexttrack']) try { navigator.mediaSession.setActionHandler(name, null); } catch { /* as above */ }
        }
    }

    // by the user, or because one has ended
    step(by) {
        const list = this.order(), at = list.indexOf(this.file);
        if (by < 0 && this.kind === 'sound' && this.media.currentTime > AGAIN_S) { this.wind(0, true); return true; }
        let to = at + by;
        if (this.repeat === 'all') to = (to + list.length) % list.length;
        if (at < 0 || !list[to]) return false;
        if (list[to] === this.file) { this.wind(0, true); this.play(); } else this.viewer.load(list[to]);
        return true;
    }

    ended() {
        if (this.repeat === 'one') { this.media.currentTime = 0; this.play(); return; }
        // Music goes on to the end of the folder, films only when they repeat
        if ((this.kind === 'sound' || this.repeat === 'all') && this.step(1)) return;
        this.draw();
        if (this.idle) this.idle.wake();
    }

    // Nobody finds out where a sound comes from when the panel is closed
    pauseUnseen() {
        const frame = window.frameElement;
        if (frame && !frame.getClientRects().length && document.pictureInPictureElement !== this.media) this.media.pause();
    }

    /* ------------------------------------------------------ controls */

    play() { this.media.play().catch(() => this.draw()); } // some browsers want a click first
    toggle() { if (this.media.paused) this.play(); else this.media.pause(); }

    // While the pointer is held, the next place waits until the last one is shown
    wind(to, done) {
        const { media } = this;
        if (!Number.isFinite(to) || !Number.isFinite(media.duration)) return;
        to = clamp(to, 0, media.duration);
        if (media.seeking && !done) this.pending = to;
        else { this.pending = null; media.currentTime = to; }
        this.draw(to);
    }

    setVolume(value) {
        this.media.volume = Math.round(clamp(value, 0, 1) * 100) / 100;
        this.media.muted = this.media.volume === 0;
    }
    mute() {
        if (!this.media.volume) this.media.volume = 0.5;
        this.media.muted = !this.media.muted;
    }
    drawVolume() {
        const { volume, muted } = this.media, now = muted ? 0 : volume;
        store.set('dezkvm.player.volume', volume);
        store.set('dezkvm.player.muted', muted);
        this.volume.set(now, Math.round(now * 100) + ' %');
        change(this.muteButton, now ? 'sound' : 'mute', now ? 'Mute' : 'Sound on', !now);
    }

    setSpeed(value) { this.media.defaultPlaybackRate = this.media.playbackRate = value; }
    changeSpeed(by) {
        const at = SPEEDS.indexOf(this.media.playbackRate);
        this.setSpeed(SPEEDS[clamp((at < 0 ? 2 : at) + by, 0, SPEEDS.length - 1)]);
    }

    changeRepeat() {
        const several = this.viewer.alike().length > 1, all = several ? ['off', 'all', 'one'] : ['off', 'one'];
        this.repeat = all[(all.indexOf(this.repeat) + 1) % all.length];
        store.set('dezkvm.player.repeat.' + this.kind, this.repeat);
        this.drawRepeat();
    }
    drawRepeat() { change(this.repeatButton, this.repeat === 'one' ? 'repeatone' : 'repeat', REPEAT[this.repeat], this.repeat !== 'off'); }

    fullScreen() {
        if (document.fullscreenEnabled) this.viewer.fullScreen();
        else if (this.media.webkitEnterFullscreen) this.media.webkitEnterFullscreen(); // iPhone
    }
    drawFull() {
        const on = this.viewer.isFull;
        change(this.full, on ? 'window' : 'full', on ? 'Leave full screen' : 'Full screen');
    }

    /* ------------------------------------------------------- drawing */

    tick() {
        cancelAnimationFrame(this.frame);
        this.frame = requestAnimationFrame(() => {
            if (this.media.paused || !this.el.isConnected) return;
            this.draw();
            this.tick();
        });
    }

    draw(at = this.pending ?? this.media.currentTime) {
        const { media } = this, { duration } = media, known = Number.isFinite(duration) && duration > 0;
        if (media.ended) change(this.playButton, 'replay', 'Play again');
        else change(this.playButton, media.paused ? 'play' : 'pause', media.paused ? 'Play' : 'Pause');
        this.el.classList.toggle('playing', !media.paused);
        setText(this.position, timeText(at));
        setText(this.length, timeText(duration));
        let loaded = 0;
        for (let i = 0; i < media.buffered.length; i++) if (media.buffered.start(i) <= at + 0.5) loaded = Math.max(loaded, media.buffered.end(i));
        this.line.set(known ? at / duration : 0, timeText(at) + ' of ' + timeText(duration), known ? loaded / duration : 0);
        this.drawMore(at);
    }
    drawMore() {}

    key(e) {
        const { media } = this, name = e.key.length === 1 ? e.key.toLowerCase() : e.key;
        const open = (this.menus || []).find(menu => menu.open);
        if (open) {
            if (name === 'Escape') open.close();
            return name === 'Escape' || open.move(name);
        }
        // A button that was reached with the tab key
        if ((name === ' ' || name === 'Enter') && e.target.closest && e.target.closest('button, a')) return false;
        const act = {
            ' ': () => this.toggle(), k: () => this.toggle(), m: () => this.mute(), f: () => this.fullScreen(), r: () => this.changeRepeat(),
            ArrowLeft: () => this.wind(media.currentTime - 5, true), ArrowRight: () => this.wind(media.currentTime + 5, true),
            j: () => this.wind(media.currentTime - 10, true), l: () => this.wind(media.currentTime + 10, true),
            ArrowUp: () => this.setVolume(media.volume + 0.05), ArrowDown: () => this.setVolume(media.volume - 0.05),
            n: () => this.step(1), p: () => this.step(-1), Home: () => this.wind(0, true), End: () => this.wind(media.duration, true),
            '<': () => this.changeSpeed(-1), '>': () => this.changeSpeed(1), ...this.moreKeys
        }[name] || (/^\d$/.test(name) ? () => this.wind(media.duration * Number(name) / 10, true) : null);
        if (!act) return false;
        act();
        if (this.idle) this.idle.wake();
        return true;
    }
}

/* -------------------------------------------------------------- films */

const SHAPES = [['contain', 'Whole picture'], ['cover', 'Fill the window'], ['none', 'Original size']];

export class FilmPlayer extends Player {
    constructor(viewer) {
        super(viewer, 'film', h('video', { playsinline: '', preload: 'metadata' }));
        const { media, el } = this;
        this.shape = 'contain';
        this.cues = [];
        this.moreKeys = { c: () => this.nextSubtitles() };
        this.said = h('div', { class: 'mp-said', hidden: true }, h('span'));
        this.begin = h('button', { class: 'mp-begin', type: 'button', 'aria-label': 'Play', onclick: () => { this.toggle(); el.focus({ preventScroll: true }); } }, icon('play', 30));
        this.subtitles = control('captions', 'Subtitles', 'C', () => this.subtitlesMenu.toggle());
        this.options = control('gear', 'Speed and picture', '', () => this.optionsMenu.toggle());
        this.small = control('pip', 'Small window over all others', '', () => this.toSmall(), 'mp-small');
        show(this.small, !!document.pictureInPictureEnabled);
        this.bar = h('div', { class: 'mp-bar' }, this.line.el, h('div', { class: 'mp-row' },
            this.previous, this.playButton, this.next,
            control('back', 'Back 10 seconds', 'J', () => this.wind(media.currentTime - 10, true), 'mp-ten'), control('forward', 'Forward 10 seconds', 'L', () => this.wind(media.currentTime + 10, true), 'mp-ten'),
            this.muteButton, this.volume.el, h('span', { class: 'mp-times' }, this.position, ' / ', this.length), h('span', { class: 'mp-space' }),
            this.pace, this.repeatButton, this.subtitles, this.options, this.small, this.save.el, this.full));
        el.append(media, h('div', { class: 'mp-wait' }), this.said, this.begin, this.bar);
        this.subtitlesMenu = new Menu(el, this.subtitles, close => [choices('Subtitles', [[null, 'Off'], ...this.texts], this.text, file => { this.showSubtitles(file, true); close(); })]);
        this.optionsMenu = new Menu(el, this.options, close => this.optionList(close));
        this.menus = [this.subtitlesMenu, this.optionsMenu];
        this.idle = hideWhenIdle(el, () => !media.paused && !this.line.held && !this.volume.held && !this.menus.some(m => m.open) &&
            !this.bar.matches(':hover') && !this.bar.querySelector(':focus-visible'));

        // A finger brings the controls first
        let finger = false, hidden = false;
        el.addEventListener('pointerdown', e => { finger = e.pointerType === 'touch'; hidden = el.classList.contains('idle'); }, true);
        media.addEventListener('click', () => {
            el.focus({ preventScroll: true });
            if (!finger) this.toggle();
            else if (!hidden && !media.paused) el.classList.add('idle');
        });
        media.addEventListener('dblclick', () => this.fullScreen());
        media.addEventListener('loadedmetadata', () => { if (!media.videoWidth) viewer.note('There is only sound: this browser does not know the format of the picture.'); });
        media.addEventListener('loadeddata', () => el.classList.add('ready'));
    }

    take(file) {
        this.el.classList.remove('ready');
        this.showSubtitles(null);
        this.texts = subtitlesOf(file, this.viewer.files);
        show(this.subtitles, this.texts.length > 0);
        super.take(file);
        if (this.texts.length && store.flag('dezkvm.player.subtitles', true)) this.showSubtitles(this.texts[0][0]);
    }

    fails() {
        this.viewer.failed('This browser cannot play this film',
            'Browsers play MP4 films with H.264 and WebM, and some of them also Matroska and H.265. Save the film to play it with a program.');
    }

    optionList(close) {
        const { media } = this, then = fn => value => { fn(value); close(); };
        return [
            choices('Speed', SPEEDS.map(s => [s, s + '×']), media.playbackRate, then(value => this.setSpeed(value)), true),
            choices('Picture' + (media.videoWidth ? ' · ' + media.videoWidth + ' × ' + media.videoHeight : ''), SHAPES, this.shape, then(value => { this.shape = value; media.style.objectFit = value; })),
            media.videoWidth > 0 && h('div', { class: 'mp-choices' }, h('div', null, h('button', { type: 'button', role: 'menuitem', onclick: then(() => this.savePicture()) }, icon('camera', 14), h('span', null, 'Save this picture'))))
        ].filter(Boolean);
    }

    savePicture() {
        const { media } = this, canvas = h('canvas', { width: media.videoWidth, height: media.videoHeight });
        canvas.getContext('2d').drawImage(media, 0, 0);
        canvas.toBlob(blob => {
            if (!blob) { toast('The picture cannot be saved', 'error'); return; }
            download(blob, bare(this.file.name) + ' ' + timeText(media.currentTime).replace(/:/g, '-') + '.png');
        }, 'image/png');
    }

    async toSmall() {
        try {
            if (document.pictureInPictureElement) await document.exitPictureInPicture();
            else await this.media.requestPictureInPicture();
        } catch { toast('The browser does not allow a small window here', 'error'); }
    }

    /* ----------------------------------------------------- subtitles */

    nextSubtitles() {
        if (!this.texts.length) return;
        const all = [null, ...this.texts.map(([file]) => file)];
        this.showSubtitles(all[(all.indexOf(this.text) + 1) % all.length], true);
    }

    async showSubtitles(file, chosen) {
        this.text = file;
        this.cues = [];
        this.drawMore(this.media.currentTime);
        this.subtitles.setAttribute('aria-pressed', String(!!file));
        if (chosen) store.set('dezkvm.player.subtitles', !!file);
        if (!file) return;
        try {
            if (file.size > SUBTITLES_MAX) throw new Error('These subtitles are too large.');
            const bytes = await this.viewer.read(file);
            if (this.text === file) this.cues = parseSubtitles(new TextDecoder(guessEncoding(bytes, true)).decode(bytes));
        } catch (err) { if (err.name !== 'AbortError' && this.text === file) toastError(err); }
        this.drawMore(this.media.currentTime);
    }

    drawMore(at) {
        const text = this.cues.length ? textAt(this.cues, at) : '';
        setText(this.said.firstChild, text);
        show(this.said, !!text);
    }
}

/* -------------------------------------------------------------- music */

export class MusicPlayer extends Player {
    constructor(viewer) {
        super(viewer, 'sound', h('audio', { preload: 'metadata' }));
        const { el, media } = this;
        this.shuffle = store.flag('dezkvm.player.shuffle', false);
        this.known = new Map(); // what is written in the songs
        this.moreKeys = { s: () => this.changeShuffle() };
        this.haze = h('div', { class: 'mp-haze' });
        this.cover = h('div', { class: 'mp-cover' });
        this.title = h('b');
        this.artist = h('span');
        this.album = h('small');
        this.shuffleButton = control('shuffle', 'Shuffle', 'S', () => this.changeShuffle());
        this.speed = control('speed', 'Speed', '', () => this.speedMenu.toggle(), 'mp-speed');
        this.queueButton = control('queue', 'Songs of this folder', '', () => this.showQueue(!this.queueOpen));
        this.queue = h('ol');
        this.count = h('span');
        this.playButton.classList.add('mp-round');
        el.append(media, this.haze,
            h('div', { class: 'mp-stage' },
                h('div', { class: 'mp-song' }, this.cover, h('div', { class: 'mp-names' }, this.title, this.artist, this.album)),
                h('aside', { class: 'mp-queue', 'aria-label': 'Songs of this folder' }, h('header', null, this.count), this.queue)),
            h('div', { class: 'mp-bar' }, h('div', { class: 'mp-row mp-line' }, this.position, this.line.el, this.length),
                h('div', { class: 'mp-row mp-three' }, h('div', null, this.muteButton, this.volume.el),
                    h('div', null, this.shuffleButton, this.previous, this.playButton, this.next, this.repeatButton),
                    h('div', null, this.pace, this.speed, this.queueButton, this.save.el, this.full))));
        this.speedMenu = new Menu(el, this.speed, close => [choices('Speed', SPEEDS.map(s => [s, s + '×']), media.playbackRate, value => { this.setSpeed(value); close(); }, true)]);
        this.menus = [this.speedMenu];
        this.drawShuffle();
    }

    /* --------------------------------------------------------- order */

    order() {
        const list = this.viewer.alike();
        if (!this.shuffle) return list;
        // The songs keep their places while the folder stays the same
        if (!this.mixed || this.mixed.length !== list.length || !list.every(file => this.mixed.includes(file))) this.mix(list);
        return this.mixed;
    }

    mix(list) {
        const rest = list.filter(file => file !== this.file);
        for (let i = rest.length - 1; i > 0; i--) {
            const k = Math.floor(Math.random() * (i + 1));
            [rest[i], rest[k]] = [rest[k], rest[i]];
        }
        this.mixed = list.includes(this.file) ? [this.file, ...rest] : rest;
    }

    changeShuffle() {
        this.shuffle = !this.shuffle;
        this.mixed = null;
        store.set('dezkvm.player.shuffle', this.shuffle);
        this.drawShuffle();
        this.drawQueue();
    }
    drawShuffle() { change(this.shuffleButton, 'shuffle', this.shuffle ? 'Shuffle is on' : 'Shuffle is off', this.shuffle); }

    /* -------------------------------------------------------- a song */

    take(file) {
        super.take(file);
        const several = this.viewer.alike().length > 1;
        show(this.shuffleButton, several);
        show(this.queueButton, several);
        if (this.queueOpen === undefined) this.showQueue(several && store.flag('dezkvm.player.queue', true) && this.viewer.body.clientWidth >= 620, true);
        this.drawCover();
        this.drawNames();
        this.drawQueue();
        this.lookInside(file);
    }

    fails() { this.viewer.failed('This browser cannot play this file', 'Save it to play it with a program.'); }

    async lookInside(file) {
        if (this.known.has(file) || !file.size) return;
        try {
            const tags = await songTags((from, to) => this.viewer.read(file, from, to), file.size);
            this.known.set(file, tags);
        } catch { return; } // the name of the file has to do
        if (this.file !== file || !this.el.isConnected) return;
        this.drawNames();
        this.drawQueue();
    }

    nameOf(file) {
        const tags = this.known.get(file);
        return tags && tags.title ? { ...tags } : { title: bare(file.name), artist: tags ? tags.artist : '', album: tags ? tags.album : '', year: tags ? tags.year : '' };
    }

    drawNames() {
        const { title, artist, album, year } = this.nameOf(this.file);
        setText(this.title, title);
        setText(this.artist, artist);
        setText(this.album, [album, year].filter(Boolean).join(' · '));
        this.tell({ title, artist, album });
    }

    drawCover() {
        const { file } = this, plain = h('span', { class: 'mp-note' }, icon('note', 72));
        this.cover.replaceChildren(plain);
        this.haze.style.backgroundImage = '';
        if (!window.DezFileIcons.isThumbable(file)) return;
        const src = this.viewer.thumb(file), picture = h('img', { alt: '', src });
        picture.addEventListener('load', () => {
            if (this.file !== file) return;
            this.cover.replaceChildren(picture);
            this.haze.style.backgroundImage = 'url("' + src + '")';
        });
    }

    /* ----------------------------------------------- songs of the folder */

    showQueue(on, quiet) {
        this.queueOpen = on;
        this.el.classList.toggle('with-queue', on);
        this.queueButton.setAttribute('aria-pressed', String(on));
        if (!quiet) store.set('dezkvm.player.queue', on);
        if (this.file) this.drawQueue();
    }

    drawQueue() {
        const list = this.order();
        setText(this.count, list.length + ' songs');
        if (this.drawn !== list || this.queue.children.length !== list.length) {
            this.drawn = list;
            this.queue.replaceChildren(...list.map(file => h('li', null, h('button', { type: 'button', onclick: () => { this.viewer.load(file); this.el.focus({ preventScroll: true }); } },
                h('i', { 'aria-hidden': 'true' }, h('u'), h('u'), h('u')), h('span', null, h('b'), h('small'))))));
        }
        list.forEach((file, i) => {
            const row = this.queue.children[i].firstChild, { title, artist } = this.nameOf(file);
            setText(row.querySelector('b'), title);
            setText(row.querySelector('small'), artist);
            row.title = file.name;
            row.dataset.n = i + 1;
            if (file === this.file) row.setAttribute('aria-current', 'true'); else row.removeAttribute('aria-current');
        });
        const now = this.queue.children[list.indexOf(this.file)];
        if (now && this.shown !== this.file) {
            this.shown = this.file;
            const top = now.offsetTop - this.queue.offsetTop, { scrollTop, clientHeight } = this.queue;
            if (top < scrollTop || top + now.offsetHeight > scrollTop + clientHeight) this.queue.scrollTop = top - clientHeight / 3;
        }
    }
}
