/*
    activity.js — what people, agents and scripts did, the newest first. New entries
    come over the event channel. The fields are those of Entry in
    mod/activity/activity.go.
*/
import { h, api, show } from './util.js';
import { live } from './live.js';
import { ports } from './ports.js';

const PAGE = 50; // entries per request, as in activity_handlers.go

const clock = time => new Date(time).toLocaleTimeString('en-GB', { hour: '2-digit', minute: '2-digit' });

function day(time) {
    const date = new Date(time), now = new Date();
    const daysAgo = Math.round((new Date(now).setHours(0, 0, 0, 0) - new Date(date).setHours(0, 0, 0, 0)) / 86400000);
    return ['Today', 'Yesterday'][daysAgo] || date.toLocaleDateString('en-GB', { weekday: 'long', day: 'numeric', month: 'long' });
}

// port is the ID of a port, or '' for everything this user may see. limit is
// for a short list of the latest entries.
export function newActivityList(port = '', limit = 0) {
    let entries = [], visible = false, stale = true;
    const list = h('div', { class: 'ac-list' });
    const more = h('button', { class: 'v-link mt-link', hidden: true, onclick: () => load(true) }, 'Show older ones');
    const el = h('div', { class: 'ac' }, list, more);

    function row(e) {
        const who = e.agent ? e.agent + (e.script ? ' (script of ' : ' (agent of ') + e.user + ')' : e.user || 'Somebody without a login';
        const place = !port && e.port && (ports.find(e.port) || { name: 'a port that is gone' }).name;
        return h('div', { class: 'ac-entry' + (e.agent ? ' agent' : '') }, h('time', { title: new Date(e.time).toLocaleString('en-GB') }, clock(e.time)),
            h('div', null, h('span', null, e.action), e.problem && h('span', { class: 'ac-problem' }, e.problem),
                h('small', null, [who, place, e.count > 1 && e.count + ' times until ' + clock(e.last)].filter(Boolean).join(' · '))));
    }

    function draw() {
        const parts = [];
        let last = '';
        for (const e of limit ? entries.slice(0, limit) : entries) {
            const now = day(e.time);
            if (now !== last) parts.push(h('h4', null, last = now));
            parts.push(row(e));
        }
        list.replaceChildren(...(parts.length ? parts : [h('p', { class: 'v-note' }, 'Nothing happened yet.')]));
    }

    async function load(older) {
        const query = new URLSearchParams({ port, before: older ? entries.at(-1).id : 0 });
        try {
            const got = await api('GET', '/api/v1/activity?' + query);
            entries = older ? [...entries, ...got] : got;
            stale = false;
            show(more, !limit && got.length === PAGE);
            draw();
        } catch (err) { list.replaceChildren(h('p', { class: 'v-note' }, err.message)); }
    }

    const off = [live.on('activity', entry => {
        if (port && entry.port !== port) return;
        if (!visible) { stale = true; return; }
        const index = entries.findIndex(e => e.id === entry.id);
        if (index >= 0) entries[index] = entry; else if (!entries.length || entry.id > entries[0].id) entries.unshift(entry);
        draw();
    }), live.on('online', on => {
        if (on && visible) load(); else stale = true;
    })];

    return {
        el,
        setVisible(on) {
            visible = on;
            if (on && stale) load();
        },
        close() { off.forEach(fn => fn()); }
    };
}
