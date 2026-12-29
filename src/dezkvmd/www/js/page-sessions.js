/*
    page-sessions.js — who has which port open, and which agent works on one
*/
import { h, show } from './util.js';
import { icon } from './icons.js';
import { account, ports, canConnect, continueAgents } from './ports.js';
import { newPage, newList, row, section } from './page.js';
import { duration } from './host-stats.js';
import { terminals } from './terminal.js';
import { jobs, newJobList } from './jobs.js';

const DRAW_MS = 15000; // the times go on

const openLink = port => canConnect(port) && h('a', { class: 'v-btn small', href: '#/port/' + port.uuid }, 'Open');

function rowsOf(port) {
    const rows = [], { agent, script, paused } = port.control;
    if (agent) rows.push(row(icon(script ? 'key' : 'robot'), agent, (script ? 'Script' : 'Agent') + ', works on ' + port.name, openLink(port)));
    for (const p of port.people || []) {
        const time = duration((Date.now() - new Date(p.since)) / 1000);
        rows.push(row(icon('person'), p.name + (p.name === account.name ? ' (you)' : ''),
            (p.watching ? 'Watches ' : agent ? 'Has open ' : 'Controls ') + port.name + ' · for ' + time, openLink(port)));
    }
    if (paused) {
        rows.push(row(icon('robot'), 'Agents and scripts have to wait', paused.by + ' took over ' + port.name + ' from them',
            account.may('input', port.uuid) && h('button', { class: 'v-btn small', onclick: () => continueAgents(port.uuid) }, 'Let them continue')));
    }
    return rows;
}

export function newPeopleList() {
    const list = newList('Nobody uses a port right now.');
    let timer = 0;
    const draw = () => list.draw(ports.all.flatMap(rowsOf));
    return {
        el: list.el, draw,
        setVisible(on) {
            clearInterval(timer);
            if (!on) return;
            draw();
            timer = setInterval(draw, DRAW_MS);
        }
    };
}

let people = null;

export const sessionsPage = {
    title: 'Active sessions',
    build() {
        people = newPeopleList();
        ports.onChange(people.draw);
        const open = newList(''), own = section('Your terminals', null, open.el);
        const drawTerminals = () => {
            show(own, terminals.all.length > 0);
            open.draw(terminals.all.map(t => row(icon('terminal'), t.title, t.stateText, h('button', { class: 'v-btn small', onclick: () => t.show() }, 'Show'))));
        };
        terminals.onChange(drawTerminals);
        drawTerminals();
        const running = newJobList(() => true, 5), jobsPart = section('Copies and images', null, running.el);
        const drawJobs = () => { running.draw(); show(jobsPart, !running.el.hidden); };
        jobs.onChange(drawJobs);
        ports.onChange(drawJobs);
        drawJobs();
        const page = newPage(this.title, null, section('On the ports', null, people.el), own, jobsPart);
        page.body.classList.add('flush');
        return page.el;
    },
    setVisible(on) { people.setVisible(on); }
};
