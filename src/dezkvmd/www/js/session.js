/*
    session.js — one session with a port: picture, sound, keyboard and mouse

    Every session has a random ID. The host says which place it has (see
    mod/control): the main page has keyboard, mouse, sound and WebRTC. The
    others watch over MJPEG and can take over, if they may use the keyboard
    and mouse. When a user opens the port a second time, the session moves
    there and ends here. It also ends while the window is in the background for
    minutes, and goes on when somebody looks at it again.
*/
import { api, randomID, store } from './util.js';
import { live } from './live.js';
import { account, ports, portWorks, isOff } from './ports.js';
import { Input } from './input.js';
import { loadLayouts, useLayout } from './layouts.js';
import { useMachine, usualShortcuts } from './machines.js';
import { PauseReminder, pauseSettings } from './pause.js';
import { Sound } from './sound.js';
import { Video } from './video.js';

// Without a word from the host the page starts as if it was the main one
const CONTROL_WAIT_MS = 1500;

/* How this browser shows the picture */
export const viewSettings = {
    get fit() { return store.flag('dezkvm.fit', true); },
    set fit(on) { store.set('dezkvm.fit', on); },
    // For small text, one of SHARPNESS in sharpen.js
    get sharpness() { return store.get('dezkvm.sharpness', 'off'); },
    set sharpness(level) { store.set('dezkvm.sharpness', level); },
    get localCursor() { return store.flag('showLocalCursor', true); },
    set localCursor(on) { store.set('showLocalCursor', on); },
    // The picture rate and the delay in the corner
    get counters() { return store.flag('dezkvm.counters', false); },
    set counters(on) { store.set('dezkvm.counters', on); },
    get ejectReminder() { return store.flag('dezkvm.ejectReminder', true); },
    set ejectReminder(on) { store.set('dezkvm.ejectReminder', on); }
};

// view: screen (gets the keys), box (gets the picture) and the functions
// onChange(), onNotice(text), onPaste(text, keys), onMagic(state), onPause()
// when the countdown to the pause changed, busy() (true while the session has to
// go on in the background)
export class Session {
    constructor(uuid, view) {
        this.uuid = uuid;
        this.view = view;
        this.prefs = {};
        this.control = null; // { main, input, watch }, null until the host said it
        this.moved = false;  // to another window
        this.away = false;   // ended while the window was in the background
        this.wasAway = false; // and the user may not know why
        this.reminder = new PauseReminder({
            id: uuid, name: () => this.port ? this.port.name : 'The port', keep: () => this.input.stay(), onChange: view.onPause
        });
        this.closed = false;
        this.startedAt = Date.now();
    }

    get port() { return ports.find(this.uuid); }
    get mayInput() { return account.may('input', this.uuid); }
    get main() { return !this.control || this.control.main; }
    // Keys and mouse go to the remote computer
    get hasInput() { return !!(this.input && this.input.active); }

    async open() {
        try {
            [this.prefs] = await Promise.all([api('GET', '/api/v1/preferences/' + this.uuid), loadLayouts()]);
        } catch (err) {
            this.view.onNotice('The settings of this port cannot be read: ' + err.message);
        }
        if (this.closed) return;
        this.use();
        this.connect();
        let video = portWorks(this.port, 'video'), online = live.online;
        const back = () => {
            const now = portWorks(this.port, 'video');
            if (now && !video) this.video.restart();
            video = now;
            // Somebody chose another kind of computer on another page
            if (this.port && !this.port.temporary && this.port.machine !== (this.prefs.machine || '')) this.readAgain();
        };
        const channel = on => {
            // The host was away, and the picture with it
            if (on && !online && this.video.mode === 'mjpeg') this.video.restart();
            online = on;
        };
        const looked = () => { if (!document.hidden) this.comeBack(); };
        document.addEventListener('visibilitychange', looked);
        // An admin changed the defaults of the host, see machine_handlers.go
        const defaults = async () => {
            await this.readAgain();
            if (!this.closed && !this.moved && !this.away) this.video.restart();
        };
        this.unsubscribe = [ports.onChange(back), live.on('online', channel), live.on('defaults', defaults),
            () => document.removeEventListener('visibilitychange', looked)];
        this.view.onChange();
    }

    connect(client = randomID()) {
        this.client = client;
        this.control = null;
        this.moved = this.away = false;
        const { uuid, prefs } = this;
        const isMain = () => this.main;
        this.sound = new Sound(uuid, client);
        this.video = new Video({
            uuid, client, prefs, isMain, sound: this.sound, box: this.view.box,
            onNotice: this.view.onNotice, onPicture: this.view.onChange
        });
        this.input = new Input(this.view.screen, {
            uuid, client, prefs,
            pictureRect: () => this.video.pictureRect(),
            onControl: control => this.setControl(control),
            onState: open => { if (!open) this.startVideo(); this.view.onChange(); },
            onAway: () => this.leave(), busy: () => !pauseSettings.on || this.view.busy(),
            onPlace: background => { if (background) this.reminder.start(); else this.reminder.stop(); }, isOff: () => isOff(this.port, 'keyboard'),
            onPaste: this.view.onPaste, onMagic: this.view.onMagic
        });
        clearTimeout(this.wait);
        this.wait = setTimeout(() => this.startVideo(), CONTROL_WAIT_MS);
    }

    startVideo() {
        clearTimeout(this.wait);
        if (!this.closed && !this.moved && !this.away && !this.video.running) this.video.start();
    }

    // The host says which place this page has
    setControl({ main, input, moved, watch, error }) {
        if (this.closed || this.moved || this.away) return;
        if (error) this.view.onNotice(error[0].toUpperCase() + error.slice(1) + '.');
        if (moved) {
            this.moved = true;
            this.end(false);
        } else {
            const before = this.main;
            this.control = { main, input, watch };
            if (this.video.running && before !== main) this.video.placeChanged();
            this.startVideo();
        }
        this.view.onChange();
    }

    // The host made room for others
    leave() {
        this.away = this.wasAway = true;
        this.end(true);
        this.view.onPause();
        if (document.hidden) this.view.onChange(); else this.comeBack();
    }

    // With the same ID the host knows this page. If the user has gone on in
    // another window meanwhile, the session stays there.
    comeBack() {
        if (!this.away || this.closed) return;
        this.connect(this.client);
        this.view.onPause();
        this.view.onChange();
    }

    // Asks for keyboard and mouse. An agent that has them is stopped.
    take() {
        if (this.moved) { this.connect(); this.view.onChange(); } else this.input.take();
    }

    end(tellHost) {
        clearTimeout(this.wait);
        this.input.close();
        this.video.stop(tellHost);
    }

    close() {
        if (this.closed) return;
        this.closed = true;
        (this.unsubscribe || []).forEach(off => off());
        if (this.input && !this.moved && !this.away) this.end(true);
    }

    use() {
        useLayout(this.prefs.keyboard_layout);
        useMachine(this.prefs.machine);
    }

    async readAgain() {
        if (this.reading) return;
        this.reading = true;
        try {
            Object.assign(this.prefs, await api('GET', '/api/v1/preferences/' + this.uuid));
            this.use();
            this.view.onChange();
        } catch { /* the next event of the port tries again */ }
        this.reading = false;
    }

    // Stores changed settings of the port. The host keeps what is left out.
    async save(changes) {
        const before = { ...this.prefs };
        Object.assign(this.prefs, changes);
        try {
            await api('POST', '/api/v1/preferences/' + this.uuid, changes);
        } catch (err) {
            Object.assign(this.prefs, before);
            throw err;
        }
        if (['streaming_mode', 'video_encoder', 'video_encoder_variant', 'video_bitrate_kbps'].some(k => k in changes)) {
            this.video.restart();
        }
        this.use();
        if (changes.enable_relative_mouse_mode === false && document.pointerLockElement) document.exitPointerLock();
        this.view.onChange();
    }

    get shortcuts() { return this.prefs.shortcuts || usualShortcuts(this.prefs.machine); }
}
