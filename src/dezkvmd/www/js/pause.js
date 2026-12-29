/*
    pause.js — the pause of a session whose window is in the background

    The host ends a session after 5 minutes in the background, so that the port
    is free for others and the encoder has nothing to do. A minute before that
    the title of the tab counts down, and a notification of the system says so
    if the user allowed it. The window itself cannot be seen at that time.
*/
import { store } from './util.js';

const PAUSE_MS = 5 * 60 * 1000; // as awayTime in mod/kvmhid/handler.go
const REMIND_MS = 60 * 1000;

/* What this browser does */
export const pauseSettings = {
    get on() { return store.flag('dezkvm.pause', true); },
    set on(on) { store.set('dezkvm.pause', on); this.known = true; },
    get notify() { return this.permission === 'granted' && store.flag('dezkvm.pauseNotify', true); },
    // Browsers only ask the user right after a click
    async setNotify(on) {
        this.known = true;
        store.set('dezkvm.pauseNotify', on);
        if (on && this.permission === 'default') await Notification.requestPermission();
        return this.notify;
    },
    // 'default' until the user decided. Without HTTPS there are none.
    get permission() { return 'Notification' in window && window.isSecureContext ? Notification.permission : 'denied'; },
    // The user knows about the pause and decided what should happen
    get known() { return store.flag('dezkvm.pauseKnown', false); },
    set known(on) { store.set('dezkvm.pauseKnown', on); }
};

// id and name() of the port, keep() to go on without the pause, onChange()
export class PauseReminder {
    constructor(options) {
        Object.assign(this, options);
        this.seconds = null; // until the pause, only while it counts down
        this.timers = [];
    }

    // The window went to the background
    start() {
        this.stop();
        this.end = Date.now() + PAUSE_MS;
        this.timers = [setTimeout(() => {
            this.count();
            if (this.seconds === null) return;
            this.notify();
            // All at once: in a hidden window browsers slow down a timer that
            // starts the next one, down to one step per minute
            for (let ms = 1000; ms <= REMIND_MS; ms += 1000) this.timers.push(setTimeout(() => this.count(), ms));
        }, PAUSE_MS - REMIND_MS)];
    }

    count() {
        const left = Math.round((this.end - Date.now()) / 1000);
        if (left <= 0) { this.stop(); return; } // also after the computer slept
        this.seconds = left;
        this.onChange();
    }

    notify() {
        if (!pauseSettings.notify) return;
        try {
            this.note = new Notification(this.name() + ' pauses in ' + this.seconds + ' seconds', {
                body: 'Its window is in the background. Click here to keep it running.',
                icon: '/favicon.png', tag: 'dezkvm-pause-' + this.id, requireInteraction: true
            });
        } catch { return; } // Android has another kind of them
        this.note.addEventListener('click', event => {
            event.preventDefault(); // Firefox would open the window
            this.stop();
            this.keep();
        });
    }

    stop() {
        this.timers.forEach(clearTimeout);
        this.timers = [];
        if (this.note) this.note.close();
        this.note = null;
        if (this.seconds === null) return;
        this.seconds = null;
        this.onChange();
    }
}
