/*
    live.js — the event channel of the page

    One websocket to /api/v1/events keeps the page up to date, so nothing is
    asked for again and again. Events (see event_handlers.go):
    hello, host, port, port_removed, lights, job, job_removed, approval,
    approval_over, activity, defaults.

        live.on('port', (data, uuid) => { ... });

    'online' reports whether the channel is open (true / false).
*/

const FIRST_RETRY_MS = 1000;
const LAST_RETRY_MS = 15000;
const PONG_MS = 4000;
const CLOSE_LOGGED_OUT = 4003;

const handlers = {};
const pings = new Map(); // id -> { sent, resolve }
let lastPing = 0;
let retryMs = FIRST_RETRY_MS;
let socket = null;

function emit(type, data, port) {
    for (const fn of [...(handlers[type] || [])]) {
        try { fn(data, port); } catch (e) { console.error('Event ' + type + ':', e); }
    }
}

function goToLogin() {
    window.location.href = '/login.html';
}

function connect() {
    const scheme = window.location.protocol === 'https:' ? 'wss://' : 'ws://';
    socket = new WebSocket(scheme + window.location.host + '/api/v1/events');
    socket.addEventListener('message', event => {
        const message = JSON.parse(event.data);
        if (message.type === 'pong') {
            const ping = pings.get(message.data.id);
            pings.delete(message.data.id);
            if (ping) ping.resolve({ ...message.data, ms: performance.now() - ping.sent });
            return;
        }
        if (message.type === 'hello') {
            live.online = true;
            retryMs = FIRST_RETRY_MS;
        }
        emit(message.type, message.data, message.port);
        if (message.type === 'hello') emit('online', true);
    });
    socket.addEventListener('close', event => {
        if (event.code === CLOSE_LOGGED_OUT) { goToLogin(); return; }
        live.online = false;
        emit('online', false);
        setTimeout(reconnect, retryMs);
        retryMs = Math.min(retryMs * 2, LAST_RETRY_MS);
    });
}

// A refused websocket does not tell why, so ask whether the login is over
function reconnect() {
    fetch('/api/v1/check', { method: 'POST', cache: 'no-store' }).then(resp => {
        if (resp.status === 401) goToLogin(); else connect();
    }, connect);
}

export const live = {
    online: false,
    start: connect,
    on(type, fn) {
        (handlers[type] = handlers[type] || []).push(fn);
        return () => { handlers[type] = handlers[type].filter(f => f !== fn); };
    },
    // Resolves to { ms, bytes, frames }: the network delay and what the MJPEG
    // stream of this page has sent so far. Null without an answer.
    ping(port, client) {
        if (!live.online || socket.readyState !== WebSocket.OPEN) return Promise.resolve(null);
        return new Promise(resolve => {
            const id = ++lastPing;
            pings.set(id, { sent: performance.now(), resolve });
            setTimeout(() => { if (pings.delete(id)) resolve(null); }, PONG_MS);
            socket.send(JSON.stringify({ type: 'ping', id, port, client }));
        });
    }
};
