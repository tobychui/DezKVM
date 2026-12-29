/*
    subtitles.js — reads the subtitles that lie next to a film: .srt and .vtt
*/
const TIME = /(?:(\d+):)?(\d{1,2}):(\d{1,2})[.,](\d{1,3})\s*-->\s*(?:(\d+):)?(\d{1,2}):(\d{1,2})[.,](\d{1,3})/;
const SIGNS = { amp: '&', lt: '<', gt: '>', nbsp: ' ', quot: '"' };

const seconds = (h, m, s, part) => Number(h || 0) * 3600 + Number(m) * 60 + Number(s) + Number((part + '00').slice(0, 3)) / 1000;

// [{ from, to, text }] in the order of the times
export function parseSubtitles(text) {
    const cues = [];
    for (const block of text.replace(/^\uFEFF/, '').replace(/\r\n?/g, '\n').split(/\n[ \t]*\n+/)) {
        const lines = block.split('\n'), at = lines.findIndex(line => TIME.test(line));
        if (at < 0) continue;
        const [, h1, m1, s1, p1, h2, m2, s2, p2] = TIME.exec(lines[at]);
        const said = lines.slice(at + 1).join('\n')
            .replace(/<[^<>\n]{0,200}>|\{\\[^{}\n]{0,200}\}/g, '') // colours, places and names
            .replace(/&(amp|lt|gt|nbsp|quot);/g, (_, name) => SIGNS[name]).trim();
        const cue = { from: seconds(h1, m1, s1, p1), to: seconds(h2, m2, s2, p2), text: said };
        if (said && cue.to > cue.from) cues.push(cue);
    }
    return cues.sort((a, b) => a.from - b.from);
}

export const textAt = (cues, time) => cues.filter(c => c.from <= time && time < c.to).map(c => c.text).join('\n');

// The files that belong to a film: film.srt, film.en.srt. Gives [[file, label]],
// the one without a language first.
export function subtitlesOf(film, files) {
    const start = film.name.replace(/\.[^.]*$/, '').toLowerCase();
    return files.filter(f => /\.(srt|vtt)$/i.test(f.name) && f.name.toLowerCase().startsWith(start) && !/[\p{L}\p{N}]/u.test(f.name[start.length]))
        .map(f => [f, f.name.slice(start.length).replace(/\.[^.]*$/, '').replace(/^[\s._-]+/, '') || 'Subtitles'])
        .sort((a, b) => a[0].name.length - b[0].name.length);
}
