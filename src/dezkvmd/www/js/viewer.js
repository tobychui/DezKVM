/*
    viewer.js — the frame of the viewer: the remote screen fills the window
    and all controls float over it

      rail       opens a panel: port, drive, settings, activity, hosts
      panel      one at a time, see panel-*.js
      toolbar    full screen, on-screen keyboard, typing, reading text,
                 screenshots and recording, sound, terminals, theme
      selector   the ports and the way back to the overview
      corner     uploads, copies and image writes, see corner.js
      counters   pictures per second and delay below on the right, if wanted

    Keys go to the remote computer only while the screen has the focus, a
    blue frame shows it. A click into a panel takes them back. While an agent
    or somebody else controls the computer, a line at the bottom says so.
*/
import { h, setText, show, store, toast, formatBits } from './util.js';
import { icon } from './icons.js';
import { live } from './live.js';
import { ports, account, PORT_STATES, portWorks, isOff, canConnect, portProblems, warningText, dismissWarning, continueAgents } from './ports.js';
import { jobs } from './jobs.js';
import { Session, viewSettings } from './session.js';
import { MAX_KEYS } from './input.js';
import { magicKeyName } from './magic-key.js';
import { setSharpness } from './sharpen.js';
import { soundSettings } from './sound.js';
import { pauseSettings } from './pause.js';
import { typeTextBox, askPaste } from './typing.js';
import { readTextBox } from './ocr.js';
import { captureBox, recording } from './capture.js';
import { newOnScreenKeyboard } from './osk.js';
import { terminals, newTerminalBox, newTerminalCount } from './terminal.js';
import { newThemeButton } from './theme-switch.js';
import { portPanel } from './panel-port.js';
import { drivePanel } from './panel-drive.js';
import { settingsPanel } from './panel-settings.js';
import { inputPanel } from './panel-input.js';
import { activityPanel } from './panel-activity.js';
import { hostsPanel } from './panel-hosts.js';
import { Corner } from './corner.js';

const TICK_MS = 1000;
const PANELS = { port: portPanel, drive: drivePanel, input: inputPanel, settings: settingsPanel, activity: activityPanel, hosts: hostsPanel };

function button(name, title, onclick, props) {
    return h('button', { class: 'v-tool', title, 'aria-label': title, onclick, ...props }, icon(name));
}
const press = (el, on) => el.setAttribute('aria-pressed', String(!!on));
// A film in the file viewer has the screen for itself, that is not meant here
const isFullScreen = () => document.fullscreenElement === document.documentElement;

export const viewer = {
    session: null,
    panel: '',            // name of the open panel
    go: () => {},         // changes the address, set by app.js

    /* ------------------------------------------------------- elements */

    build() {
        this.picture = h('div', { class: 'v-picture' });
        this.screen = h('div', { class: 'v-screen', tabindex: '0', role: 'application', 'aria-label': 'Remote screen' }, this.picture);
        this.message = h('div', { class: 'v-message', hidden: true });
        this.notices = h('div', { class: 'v-notices', role: 'status' });
        this.magic = h('div', { class: 'v-magic', role: 'status', hidden: true });
        this.counters = newCounters();

        this.railButtons = {
            port: button('screen', 'Port', () => this.togglePanel('port')),
            drive: button('drive', 'USB drive', () => this.togglePanel('drive')),
            input: button('input', 'Keyboard and mouse', () => this.togglePanel('input')),
            settings: button('gear', 'Settings', () => this.togglePanel('settings')),
            activity: button('clock', 'Activity', () => this.togglePanel('activity')),
            hosts: button('host', 'Hosts', () => this.togglePanel('hosts'))
        };
        this.rail = h('div', { class: 'v-left' },
            h('nav', { class: 'v-rail v-box', 'aria-label': 'Panels' }, Object.values(this.railButtons)),
            h('button', { class: 'v-rail-hide v-box', title: 'Hide', 'aria-label': 'Hide the panels', onclick: () => this.showRail(false) }, icon('left')));

        this.panelTitle = h('h2');
        this.panelBody = h('div', { class: 'v-panel-body' });
        this.expandButton = button('expand', 'Expand', () => {
            store.set('dezkvm.panelexpanded', !store.flag('dezkvm.panelexpanded', false));
            this.sizePanel();
        }, { class: 'v-icon-btn' });
        this.panelBox = h('aside', { class: 'v-panel v-box', hidden: true },
            h('header', null, this.panelTitle, this.expandButton,
                h('button', { class: 'v-icon-btn', title: 'Close', 'aria-label': 'Close', onclick: () => this.closePanel() }, icon('close'))),
            this.panelBody);

        this.tools = {
            full: button('full', 'Full screen', () => this.toggleFullScreen()),
            keyboard: button('keyboard', 'On-screen keyboard', () => this.keyboard.toggle()),
            type: button('clipboard', 'Type text', () => this.popovers.type.toggle()),
            read: button('text', 'Read text from the screen', () => this.popovers.read.toggle()),
            capture: button('camera', 'Screenshot and recording', () => this.popovers.capture.toggle()),
            sound: button('sound', 'Sound', () => this.popovers.sound.toggle()),
            terminal: button('terminal', 'Terminal', () => this.popovers.terminal.toggle())
        };
        const t = this.tools;
        t.terminal.append(newTerminalCount());
        this.recordingTime = h('button', { class: 'v-recording', title: 'Recording', hidden: true, onclick: () => this.popovers.capture.toggle() });
        const terminalBox = newTerminalBox(() => this.popovers.terminal.close(true));
        terminals.onLeave = () => this.focusScreen();
        this.popovers = {
            type: this.newPopover(t.type, 'Type text', typeTextBox),
            read: this.newPopover(t.read, 'Read text', readTextBox),
            capture: this.newPopover(t.capture, 'Screenshot', captureBox),
            sound: this.newPopover(t.sound, 'Sound', soundBox),
            terminal: this.newPopover(t.terminal, 'Terminal', (v, popover) => {
                popover.onOpen = terminalBox.opened;
                return terminalBox.el;
            })
        };
        this.selectorDot = h('span', { class: 'status-dot' });
        this.selectorName = h('span', { class: 'v-selector-name' });
        this.selector = h('button', { class: 'v-selector v-box', 'aria-haspopup': 'true', onclick: () => this.popovers.ports.toggle() },
            this.selectorDot, this.selectorName, icon('down', 16));
        this.popovers.ports = this.newPopover(this.selector, 'Ports', portsBox);
        this.top = h('div', { class: 'v-top' },
            h('div', { class: 'v-toolbar v-box', role: 'toolbar', 'aria-label': 'Tools' },
                h('button', { class: 'v-tool narrow', title: 'Hide the toolbar', 'aria-label': 'Hide the toolbar', onclick: () => this.showTop(false) }, icon('right', 16)),
                t.full, t.keyboard, t.type, t.read, t.capture, this.recordingTime, t.sound, t.terminal, newThemeButton()),
            this.selector, Object.values(this.popovers).map(p => p.el));

        this.edges = {
            left: h('button', { class: 'v-edge left', title: 'Show the panels', 'aria-label': 'Show the panels', hidden: true, onclick: () => this.showRail(true) }),
            right: h('button', { class: 'v-edge right', title: 'Show the toolbar', 'aria-label': 'Show the toolbar', hidden: true, onclick: () => this.showTop(true) })
        };
        this.keyboard = newOnScreenKeyboard(this);
        this.corner = new Corner(this);

        this.el.append(this.screen, this.message, this.notices, this.magic, this.counters.el, this.rail, this.panelBox,
            this.top, this.edges.left, this.edges.right, this.keyboard.el, this.corner.el);

        // Escape closes what is open and gives the keys back to the screen
        this.el.addEventListener('keydown', e => {
            if (e.key !== 'Escape' || this.screen.contains(e.target)) return;
            const open = Object.values(this.popovers).find(p => !p.el.hidden);
            if (open) open.close(); else if (this.panel) this.closePanel();
        });
        this.screen.addEventListener('mousedown', () => {
            this.closePopovers();
            if (this.session && this.session.sound) this.session.sound.resume();
        });
        document.getElementById('windows').addEventListener('pointerdown', () => this.closePopovers());
        document.addEventListener('keydown', () => { if (this.session && this.session.sound) this.session.sound.resume(); }, true);
        document.addEventListener('click', () => { if (this.session && this.session.sound) this.session.sound.resume(); }, true);
        document.addEventListener('fullscreenchange', () => this.fullScreenChanged());
        document.addEventListener('pointerlockchange', () => this.update());
        ports.onChange(() => this.update());
        jobs.onChange(() => { this.corner.draw(); this.update(); });
        live.on('online', () => this.update());
        const placed = new ResizeObserver(() => { this.placePanel(); this.sharpen(); });
        for (const el of [this.el, this.top, this.panelBox, this.notices, ...Object.values(this.popovers).map(p => p.el)]) placed.observe(el);
        this.showRail(store.flag('dezkvm.rail', true), true);
        this.showTop(store.flag('dezkvm.toolbar', true), true);
    },

    init(el, go) {
        this.el = el;
        this.go = go;
        this.build();
    },

    /* -------------------------------------------------- open and close */

    open(uuid) {
        if (this.session && this.session.uuid === uuid) { this.focusScreen(); return; }
        this.endSession();
        show(this.el, true);
        this.applyView();
        this.session = new Session(uuid, {
            screen: this.screen, box: this.picture,
            onChange: () => this.update(),
            onNotice: text => toast(text, 'warning', 8000),
            onPaste: (text, keys) => askPaste(this, text, keys),
            onMagic: state => this.showMagic(state),
            onPause: () => this.onPause(),
            busy: () => !!recording.time
        });
        this.corner.open(uuid);
        this.session.open().then(() => {
            this.update();
            if (this.panel) this.openPanel(this.panel);
        });
        this.timer = setInterval(() => this.tick(), TICK_MS);
        if (store.flag('dezkvm.portpanel', true) && window.innerWidth > 1100) this.openPanel('port');
        this.focusScreen();
        this.update();
    },

    endSession() {
        clearInterval(this.timer);
        recording.stop();
        this.closePanel(true);
        this.closePopovers();
        for (const p of Object.values(this.popovers)) p.reset();
        for (const panel of Object.values(this.panels || {})) if (panel.close) panel.close();
        this.panels = {};
        this.panelBody.replaceChildren();
        if (this.keyboard.visible) this.keyboard.toggle(false);
        if (this.session) this.session.close();
        this.session = null;
        this.delays = [];
        this.corner.close();
    },

    close() {
        this.endSession();
        if (document.fullscreenElement) document.exitFullscreen();
        show(this.el, false);
        this.corner.place();
    },

    // A page lies over the viewer. The session goes on meanwhile.
    setCovered(on) {
        if (this.el.inert === on) return;
        this.el.inert = on;
        this.runPanel(on ? '' : this.panel);
        this.el.classList.toggle('covered', on); // the session goes on behind the page
        this.corner.place();
        if (!on) this.focusScreen();
    },

    onPause() {}, // set by app.js, for the title

    // For the title: what the user cannot see while the window is behind others
    get pauseText() {
        const { session } = this;
        if (!session) return '';
        if (session.away) return 'Paused';
        const { seconds } = session.reminder;
        return seconds === null ? '' : 'Pause in ' + seconds + ' s';
    },

    // Whether this user can have the keyboard of the port at all
    get mayType() {
        const { session } = this;
        return !!session && session.mayInput && !isOff(session.port, 'keyboard');
    },

    /* -------------------------------------------------------- updating */

    async tick() {
        const session = this.session;
        this.corner.tick();
        if (!session || !session.video) return;
        await session.video.measure().catch(() => {});
        if (session !== this.session) return;
        this.delays = [...(this.delays || []), session.video.stats.delay].slice(-30);
        const panel = this.panels[this.panel];
        if (panel && panel.tick) panel.tick();
        const popover = Object.values(this.popovers).find(p => !p.el.hidden);
        if (popover && popover.onTick) popover.onTick();
        this.update();
    },

    updateCounters() {
        const { session } = this;
        const on = viewSettings.counters && !!session && !session.moved && !!session.video && !!session.video.size;
        show(this.counters.el, on);
        if (!on) return;
        this.counters.draw(session.video);
        // Above the messages if there is no room beside them
        const { el } = this.counters, line = this.notices.getBoundingClientRect();
        el.style.marginBottom = line.height && line.right + 8 > el.getBoundingClientRect().left ? line.height + 8 + 'px' : '';
    },

    update() {
        if (this.el.hidden) return;
        const { session, tools } = this;
        const port = session && session.port;
        const state = port && PORT_STATES[port.state];
        this.selectorDot.className = 'status-dot ' + (state ? state.dot : '');
        setText(this.selectorName, port ? port.name : 'Unknown port');
        press(tools.full, isFullScreen());
        const may = permission => !!session && account.may(permission, session.uuid);
        const mayType = this.mayType, seen = !isOff(port, 'video');
        if (!mayType && this.keyboard.visible) this.keyboard.toggle(false);
        press(tools.keyboard, this.keyboard.visible);
        if (this.keyboard.visible) this.keyboard.relabel();
        show(tools.keyboard, mayType);
        show(tools.type, mayType);
        show(tools.read, seen);
        show(tools.capture, seen);
        show(tools.sound, seen && !isOff(port, 'sound'));
        show(tools.terminal, account.terminal);
        show(this.railButtons.drive, (may('files') || may('power')) && !isOff(port, 'drive'));
        show(this.railButtons.input, mayType);
        show(this.railButtons.hosts, account.administration);
        if (this.panel && this.railButtons[this.panel].hidden) this.closePanel(true);
        this.el.classList.toggle('watching', !session || !session.hasInput);
        show(this.recordingTime, !!recording.time);
        if (recording.time) setText(this.recordingTime, recording.time);
        const silent = soundSettings.muted || !soundSettings.on;
        if (this.silent !== silent) {
            this.silent = silent;
            tools.sound.replaceChildren(icon(silent ? 'mute' : 'sound'));
        }
        this.updateMessage(session, port);
        this.updateNotices(session, port);
        this.updateCounters();
        this.sharpen();
        for (const panel of Object.values(this.panels || {})) panel.update();
        if (this.panel) setText(this.panelTitle, PANELS[this.panel].title(this));
        for (const p of Object.values(this.popovers)) if (!p.el.hidden && p.onUpdate) p.onUpdate();
    },

    // What to see instead of the picture
    updateMessage(session, port) {
        let title = '', text = '', action = null;
        if (session && session.moved) {
            title = 'You opened this port somewhere else';
            text = 'Picture, sound, keyboard and mouse moved to the other window or device.';
            action = 'Use it here';
        } else if (session && session.away) {
            title = 'The session is paused';
            text = 'This window was in the background for 5 minutes, so the port is free for others.';
            action = 'Go on';
        } else if (session && ports.loaded && !port) {
            title = 'This port does not exist';
            text = 'It was forgotten, the address is wrong, or you may not use it.';
        } else if (port && port.state === 'disconnected') {
            title = 'The port unit is not connected';
            text = 'The session goes on when it is back.';
        } else if (isOff(port, 'video')) {
            title = 'The screen is switched off';
            text = 'The settings of this port say that it is not connected.';
        } else if (port && !portWorks(port, 'video')) {
            const video = port.parts.video || {};
            title = video.state === 'starting' ? 'The video is starting…' : 'No video';
            text = video.reason || '';
        } else if (session && session.video && !session.video.size) {
            title = 'Waiting for the picture…';
        } else if (port && port.signal === 'none') {
            title = 'No signal, or the screen is black';
            text = 'The computer may be off or asleep.' + (session.mayInput && portWorks(port, 'keyboard') ? ' Keyboard and mouse work all the same.' : '');
        }
        const key = title + text + action;
        show(this.message, !!title);
        this.message.classList.toggle('solid', !!(session && (session.moved || ports.loaded && !port)));
        if (key === this.messageKey) return;
        this.messageKey = key;
        this.message.replaceChildren(h('div', null, h('h3', null, title), h('p', null, text),
            action ? h('button', { class: 'v-btn primary', onclick: () => { if (this.session.away) this.session.comeBack(); else this.session.take(); this.focusScreen(); } }, action) : ''));
    },

    updateNotices(session, port) {
        const list = []; // text, then a name and a function for every button
        if (!live.online) list.push(['The connection to the host was lost. Trying again…']);
        if (session && !session.moved && !session.away && port && port.state !== 'disconnected') {
            list.push(...this.controlNotices(session, port));
            if (session.wasAway && !pauseSettings.known) list.push(this.pauseNotice(session));
            if (port.warning) list.push([warningText(port.warning), ...(session.mayInput ? ['Dismiss', () => dismissWarning(port.uuid)] : [])]);
            else if (!session.mayInput || isOff(port, 'keyboard')) { /* the keyboard does not matter */ } else if (!portWorks(port, 'keyboard')) {
                list.push([portProblems(port).find(t => t.startsWith('Keyboard')) || 'Keyboard and mouse are starting…']);
            } else if (port.keyboard_host === 'none') {
                list.push(['The remote computer does not see the keyboard. It may be off, or the USB cable to it is missing.']);
            }
            const sound = session.sound;
            if (sound && sound.blocked && soundSettings.on && !soundSettings.muted) list.push(['Click anywhere to hear the sound.']);
            if (session.mayInput && session.input && session.input.relative && !session.input.locked) {
                list.push(['Click the screen to move the remote mouse. Esc gives it back.']);
            }
        }
        const key = JSON.stringify(list); // leaves out the functions
        if (key === this.noticeKey) return;
        this.noticeKey = key;
        this.notices.replaceChildren(...list.map(([text, ...actions]) => {
            const line = h('div', { class: 'v-notice v-box' }, h('span', null, text));
            for (let i = 0; i < actions.length; i += 2) line.append(h('button', { class: 'v-link', onclick: actions[i + 1] }, actions[i]));
            return line;
        }));
    },

    // Once, after the first pause: what should happen the next time
    pauseNotice(session) {
        const done = () => { session.wasAway = false; this.update(); };
        const remind = async () => {
            if (await pauseSettings.setNotify(true)) toast('A notification comes one minute before the next pause');
            else toast('This browser does not allow notifications here. The title of the tab counts down instead.', 'warning', 8000);
            done();
        };
        return ['The picture was paused because this window was in the background for 5 minutes.',
            ...(pauseSettings.permission === 'default' ? ['Remind me before', remind] : []),
            'Never pause', () => { pauseSettings.on = false; done(); },
            'OK', () => { pauseSettings.known = true; done(); }];
    },

    // Who has keyboard and mouse when this page has not
    controlNotices(session, port) {
        const { agent, script, person, paused } = port.control || {}, { control } = session;
        const takeOver = session.mayInput ? ['Take over', () => { session.take(); this.focusScreen(); }] : [];
        if (agent) return [[agent + (script ? ' (a script)' : ' (an agent)') + ' works on this computer.', ...takeOver]];
        if (control && !control.main) return [[(person || 'Somebody else') + ' controls this computer, you are watching.', ...takeOver]];
        if (!session.mayInput) {
            return session.watchKnown ? [] : [['You can only watch this computer.', 'OK', () => { session.watchKnown = true; this.update(); }]];
        }
        if (paused && this.hiddenPause !== paused.since) {
            return [[(paused.by === account.name ? 'You' : paused.by) + ' took over, so agents and scripts may not do anything on this port.',
                'Let them continue', () => continueAgents(port.uuid),
                'Hide', () => { this.hiddenPause = paused.since; this.update(); }]];
        }
        return [];
    },

    // What the magic key collected, see magic-key.js
    showMagic(state) {
        show(this.magic, !!state);
        if (!state) return;
        const { names } = state;
        this.magic.replaceChildren(
            h('div', null, names.length ? names.map((name, i) => [i ? ' + ' : '', h('kbd', null, name)]) : 'Press up to ' + MAX_KEYS + ' keys'),
            h('small', null, magicKeyName(state.magic) + (names.length ? ' to Send' : ' to Cancel')));
    },

    /* ----------------------------------------------------------- parts */

    togglePanel(name) {
        if (this.panel === name) this.closePanel(); else this.openPanel(name);
    },

    openPanel(name) {
        if (!this.session) return;
        this.panels = this.panels || {};
        if (!this.panels[name]) {
            this.panels[name] = PANELS[name].build(this);
            this.panels[name].el.classList.add('v-panel-page');
            this.panelBody.append(this.panels[name].el);
        }
        this.panel = name;
        store.set('dezkvm.portpanel', name === 'port');
        for (const [n, panel] of Object.entries(this.panels)) show(panel.el, n === name);
        this.runPanel(name);
        this.sizePanel();
        show(this.panelBox, true);
        this.el.classList.add('with-panel');
        for (const [n, b] of Object.entries(this.railButtons)) press(b, n === name);
        this.showRail(true, true);
        if (this.panels[name].opened) this.panels[name].opened();
        this.update();
    },

    // Tells the panels with live numbers of their own which one is visible
    runPanel(name) {
        for (const [n, panel] of Object.entries(this.panels || {})) if (panel.setVisible) panel.setVisible(n === name);
    },

    // Some pages of the drive panel need more room: 'medium' or 'wide', and
    // the wide ones can be expanded to the whole window
    sizePanel() {
        const panel = this.panels[this.panel];
        const size = (panel && panel.size && panel.size()) || '';
        const expanded = size === 'wide' && store.flag('dezkvm.panelexpanded', false);
        for (const name of ['medium', 'wide']) this.panelBox.classList.toggle(name, size === name);
        this.panelBox.classList.toggle('expanded', expanded);
        show(this.expandButton, size === 'wide');
        this.expandButton.replaceChildren(icon(expanded ? 'shrink' : 'expand'));
        this.expandButton.title = expanded ? 'Make smaller' : 'Expand';
        this.expandButton.setAttribute('aria-label', this.expandButton.title);
        this.placePanel();
    },

    // A wide panel leaves room for the toolbar. Without enough room it lies
    // on top of it, so that its own buttons can be reached.
    placePanel() {
        this.el.style.setProperty('--v-toolbar', this.top.offsetWidth + 'px');
        const { right } = this.panelBox.getBoundingClientRect(); // 0 while it is closed
        this.panelBox.classList.toggle('over', !this.top.hidden && right > this.top.getBoundingClientRect().left);
        // The messages stay in the middle of the window, the panel ends above
        const line = this.notices.getBoundingClientRect();
        this.el.style.setProperty('--v-below', line.height && right > line.left ? line.height + 12 + 'px' : '0px');
        for (const popover of Object.values(this.popovers)) if (!popover.el.hidden) popover.place();
        this.corner.place();
    },

    closePanel(quiet) {
        if (!this.panel) return;
        this.panel = '';
        this.runPanel('');
        show(this.panelBox, false);
        this.el.classList.remove('with-panel');
        for (const b of Object.values(this.railButtons)) press(b, false);
        if (quiet) return;
        store.set('dezkvm.portpanel', false);
        this.focusScreen();
    },

    showRail(on, quiet) {
        show(this.rail, on);
        show(this.edges.left, !on);
        store.set('dezkvm.rail', on);
        if (!on) this.closePanel(true);
        if (!quiet) this.focusScreen();
    },

    showTop(on, quiet) {
        show(this.top, on);
        show(this.edges.right, !on);
        store.set('dezkvm.toolbar', on);
        if (!on) this.closePopovers();
        if (!quiet) this.focusScreen();
    },

    focusScreen() {
        if (this.session && !this.el.hidden && !this.el.inert) this.screen.focus({ preventScroll: true });
    },

    applyView() {
        this.el.classList.toggle('fit', viewSettings.fit);
        this.el.classList.toggle('hide-cursor', !viewSettings.localCursor);
        this.sharpen();
    },

    // The strength depends on the size of the picture
    sharpen() {
        const { session } = this, at = session && session.video && session.video.pictureRect();
        this.el.classList.toggle('sharp', !!at && setSharpness(viewSettings.sharpness, at.scale));
    },

    typeText(text) {
        this.showTop(true, true);
        this.popovers.type.open();
        this.popovers.type.fill(text);
    },

    async toggleFullScreen() {
        try {
            if (isFullScreen()) await document.exitFullscreen();
            else await document.documentElement.requestFullscreen();
        } catch { toast('The browser does not allow full screen here.', 'error'); }
        this.focusScreen();
    },

    fullScreenChanged() {
        // Lets keys like Esc, Alt+Tab and Win reach the remote computer (Chrome, Edge)
        if (navigator.keyboard && navigator.keyboard.lock) {
            if (isFullScreen()) navigator.keyboard.lock().catch(() => {});
            else navigator.keyboard.unlock();
        }
        this.tools.full.replaceChildren(icon(isFullScreen() ? 'window' : 'full'));
        this.update();
    },

    /* -------------------------------------------- boxes of the toolbar */

    closePopovers() {
        for (const p of Object.values(this.popovers)) if (!p.el.hidden) p.close(true);
    },

    // build(viewer, popover) returns the content, made when it opens first
    newPopover(owner, title, build) {
        const el = h('div', { class: 'v-popover v-box', role: 'dialog', 'aria-label': title, hidden: true });
        const popover = {
            el, onOpen: null, onTick: null, onUpdate: null, built: false,
            toggle: () => { if (el.hidden) popover.open(); else popover.close(); },
            open: () => {
                if (!el.hidden) return;
                this.closePopovers();
                if (!popover.built) {
                    popover.built = true;
                    el.append(build(this, popover));
                }
                show(el, true);
                press(owner, true);
                popover.place();
                if (popover.onOpen) popover.onOpen();
            },
            // Below its button, but inside of the window
            place: () => {
                const row = this.top.getBoundingClientRect(), at = owner.getBoundingClientRect();
                const left = Math.min(at.left, window.innerWidth - el.offsetWidth - 12);
                el.style.left = Math.max(12, left) - row.left + 'px';
            },
            close: quiet => {
                show(el, false);
                press(owner, false);
                if (!quiet) this.focusScreen();
            },
            // Hides the box while fn runs, for marking an area of the screen
            hideWhile: async fn => {
                el.classList.add('away');
                try { return await fn(); } finally { el.classList.remove('away'); }
            },
            reset: () => {
                el.replaceChildren();
                popover.built = false;
                popover.onOpen = popover.onTick = popover.onUpdate = null;
            }
        };
        return popover;
    }
};

/* ------------------------------------------------------------ counters */

const whole = value => value === null ? '–' : String(Math.round(value));

function newCounters() {
    const fps = h('b'), delay = h('b'), stream = h('small'), more = h('small');
    return {
        // They change every second, too often to be read out
        el: h('div', { class: 'v-counters', 'aria-hidden': 'true', hidden: true },
            h('div', null, h('span', null, fps, 'FPS'), h('span', null, delay, 'ms')), stream, more),
        draw({ stats, size, mode, encoder }) {
            setText(fps, whole(stats.fps));
            setText(delay, whole(stats.delay));
            setText(stream, [mode === 'webrtc' ? 'WebRTC' : 'MJPEG', size.width + ' × ' + size.height, stats.bits !== null && formatBits(stats.bits)].filter(Boolean).join(' · '));
            setText(more, [encoder && encoder.replace(/ \(.*/, ''), stats.buffer !== null && whole(stats.buffer) + ' ms buffer', stats.dropped !== null && stats.dropped + ' dropped',
                stats.lost !== null && stats.lost + ' lost'].filter(Boolean).join(' · '));
            show(more, !!more.textContent);
        }
    };
}

/* ---------------------------------------------------- content of boxes */

function portsBox(v, popover) {
    const list = h('div', { class: 'v-menu' });
    popover.onUpdate = () => {
        const key = JSON.stringify([ports.all.map(p => [p.uuid, p.name, p.state, canConnect(p)]), v.session && v.session.uuid]);
        if (key === popover.key && list.childElementCount) return;
        popover.key = key;
        list.replaceChildren(
            ...ports.all.map(port => h('button', {
                class: 'v-menu-item' + (v.session && v.session.uuid === port.uuid ? ' active' : ''),
                disabled: !canConnect(port),
                onclick: () => { popover.close(); v.go('port/' + port.uuid); }
            }, h('span', { class: 'status-dot ' + PORT_STATES[port.state].dot }), h('span', null, port.name),
            h('small', null, PORT_STATES[port.state].text))),
            h('hr'),
            h('button', { class: 'v-menu-item', onclick: () => v.go('') }, icon('grid', 16), h('span', null, 'All ports'),
                h('small', null, 'ends this session')));
    };
    popover.onOpen = popover.onUpdate;
    return list;
}

function soundBox(v, popover) {
    const mute = h('button', { class: 'v-btn' });
    const value = h('output');
    const volume = h('input', { type: 'range', min: 0, max: 200, step: 5, 'aria-label': 'Volume' });
    const off = h('p', { class: 'v-note' }, 'The sound is switched off in the settings.');
    const draw = () => {
        setText(mute, soundSettings.muted ? 'Sound on' : 'Mute');
        volume.value = soundSettings.volume;
        setText(value, soundSettings.volume + '%');
        off.hidden = soundSettings.on;
    };
    const apply = () => { v.session.sound.applyVolume(); draw(); v.update(); };
    mute.addEventListener('click', () => { soundSettings.muted = !soundSettings.muted; apply(); });
    volume.addEventListener('input', () => { soundSettings.volume = volume.value; soundSettings.muted = false; apply(); });
    popover.onOpen = draw;
    return h('div', { class: 'v-stack' }, h('label', { class: 'v-field' }, 'Volume', h('span', { class: 'v-row' }, volume, value)), mute, off);
}
