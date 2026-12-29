/*
    host-power.js — restarting and shutting down the host. Both need the own
    password. The dialog and what covers the page meanwhile are in index.html.
*/
import { api, openModal } from './util.js';
import { host } from './ports.js';

const $ = window.jQuery;

function setText(id, text) {
    document.getElementById(id).textContent = text;
}

let powerAction = null;

const POWER_TEXT = {
    reboot: {
        title: 'Restart the KVM host?',
        body: 'The host restarts now. All KVM sessions, terminals and file transfers are disconnected; the page reconnects when the host is back.',
        button: 'Restart host',
        progress: 'Restarting…'
    },
    shutdown: {
        title: 'Shut down the KVM host?',
        body: 'The host powers off now. All KVM sessions end, and DezKVM stays offline until the host is powered on again by hand.',
        button: 'Shut down host',
        progress: 'Shutting down…'
    }
};

export function openPowerDialog(action) {
    const text = POWER_TEXT[action];
    if (!text) return;
    powerAction = action;
    setText('mtPowerTitle', text.title);
    setText('mtPowerText', text.body);
    setText('mtPowerConfirm', text.button);
    setText('mtPowerError', '');
    const input = document.getElementById('mtPowerPassword');
    input.value = '';
    openModal(document.getElementById('mtPowerModal'), { onHidden: function () { input.value = ''; } });
}

function submitPower() {
    const action = powerAction;
    const input = document.getElementById('mtPowerPassword');
    const button = document.getElementById('mtPowerConfirm');
    if (!action) return;
    if (!input.value) {
        setText('mtPowerError', 'Enter your password.');
        input.focus();
        return;
    }
    button.classList.add('loading');
    setText('mtPowerError', '');
    api('POST', '/api/v1/host/power', { action: action, password: input.value }).then(function () {
        input.value = '';
        $('#mtPowerModal').modal('hide');
        watchPowerAction(action);
    }).catch(function (err) {
        setText('mtPowerError', err.status === 403 && /password/i.test(err.message) ? 'Wrong password.' : err.message);
        input.select();
    }).finally(function () { button.classList.remove('loading'); });
}

/* Follow the host going down (and, for a restart, coming back) */
function watchPowerAction(action) {
    const text = POWER_TEXT[action];
    const overlay = document.getElementById('mtPowerOverlay');
    const spinner = document.getElementById('mtOverlaySpinner');
    const closeBtn = document.getElementById('mtOverlayClose');
    const hostname = host.name || 'the host';
    setText('mtOverlayTitle', text.progress);
    setText('mtOverlayText', 'Waiting for ' + hostname + ' to go offline…');
    spinner.style.display = '';
    closeBtn.style.display = 'none';
    overlay.style.display = '';

    const started = Date.now();
    let wentDown = false;

    function ping() {
        const ctrl = new AbortController();
        const timer = setTimeout(function () { ctrl.abort(); }, 3000);
        return fetch('/api/v1/host/summary', { cache: 'no-store', credentials: 'same-origin', signal: ctrl.signal })
            .then(function (resp) {
                clearTimeout(timer);
                return resp.ok ? resp.json().catch(function () { return {}; }) : {};
            }, function () {
                clearTimeout(timer);
                return null; // unreachable
            });
    }

    function fail(message) {
        spinner.style.display = 'none';
        setText('mtOverlayTitle', action === 'reboot' ? 'The host did not restart' : 'The host did not shut down');
        setText('mtOverlayText', message);
        closeBtn.style.display = '';
    }

    function tick() {
        ping().then(function (state) {
            const elapsed = (Date.now() - started) / 1000;
            if (!wentDown) {
                if (state === null) {
                    wentDown = true;
                    if (action === 'shutdown') {
                        spinner.style.display = 'none';
                        setText('mtOverlayTitle', 'The host is shutting down');
                        setText('mtOverlayText', 'dezkvmd has stopped and ' + hostname + ' is powering off. Power it on again to use DezKVM. You can close this page.');
                        return;
                    }
                    setText('mtOverlayText', hostname + ' is restarting. This page reconnects when it is back online.');
                } else if (state.power_error) {
                    fail(state.power_error);
                    return;
                } else if (elapsed > 90) {
                    fail(hostname + ' is still running 90 seconds after the request. Check the dezkvmd log on the host.');
                    return;
                }
            } else if (state !== null) {
                setText('mtOverlayTitle', 'Back online');
                setText('mtOverlayText', 'Reloading…');
                setTimeout(function () { window.location.reload(); }, 800);
                return;
            } else if (elapsed > 300) {
                setText('mtOverlayText', hostname + ' is taking longer than usual to come back. Still waiting…');
            }
            setTimeout(tick, 2000);
        });
    }
    setTimeout(tick, 1500);
}

$('#mtOverlayClose').on('click', () => { document.getElementById('mtPowerOverlay').style.display = 'none'; });
$('#mtPowerConfirm').on('click', submitPower);
$('#mtPowerPassword').on('keydown', function (e) {
    if (e.key === 'Enter') { e.preventDefault(); submitPower(); }
});
