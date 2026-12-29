/*
    panel-hosts.js — the Hosts panel: how busy the KVM host is, and the way
    to its settings
*/
import { h, setText } from './util.js';
import { newHostStats } from './host-stats.js';

export const hostsPanel = {
    title: () => 'Hosts',

    build(viewer) {
        const name = h('p', { class: 'v-note' });
        const stats = newHostStats({
            chartHeight: 130,
            onSummary: s => setText(name, [s.hostname, s.model].filter(Boolean).join(' · '))
        });
        const el = h('div', { class: 'v-hosts mt-root' }, name, stats.el,
            h('footer', null, h('button', { class: 'v-btn', onclick: () => viewer.go('settings') }, 'Host settings')));
        return { el, update() {}, size: () => 'medium', setVisible: stats.setVisible };
    }
};
