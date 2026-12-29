/*
    song-tags.js — title, artist and album that are written into a song

    Reads ID3 (MP3), the comments of FLAC, Ogg and Opus, and those of MP4
    files. Only the parts of the file that are needed are loaded.
*/
const WINDOW = 64 << 10; // is loaded at once
const LONGEST = 4096;    // of one text
const MANY = 400;        // entries, more than any song has

const latin = bytes => String.fromCharCode(...bytes);
const decode = (bytes, encoding, options) => new TextDecoder(encoding, options).decode(bytes);

// Old songs say that their texts are Latin letters and mean those of the
// country they come from. Japanese ones can be told by their kana.
export function oldText(bytes) {
    if (!bytes.some(b => b > 0x7f)) return latin(bytes);
    try { return decode(bytes, 'utf-8', { fatal: true }); } catch { /* something else */ }
    try {
        const text = decode(bytes, 'shift_jis', { fatal: true });
        if (/[\u3040-\u30ff]/.test(text)) return text;
    } catch { /* not that */ }
    return decode(bytes, 'windows-1252');
}

// Gives parts of the file and keeps the last one
class Parts {
    constructor(read, size) { Object.assign(this, { read, size, from: 0, bytes: new Uint8Array(0) }); }
    async get(at, length) {
        const end = Math.min(at + length, this.size);
        if (!(at >= 0) || at >= end) return new Uint8Array(0);
        if (at < this.from || end > this.from + this.bytes.length) {
            this.bytes = await this.read(at, Math.min(this.size, Math.max(end, at + WINDOW)));
            this.from = at;
        }
        return this.bytes.subarray(at - this.from, end - this.from);
    }
}

const big = (b, at, n) => { let v = 0; for (let i = 0; i < n; i++) v = v * 256 + (b[at + i] || 0); return v; };
const little = (b, at) => big([b[at + 3], b[at + 2], b[at + 1], b[at]], 0, 4);
const sevens = (b, at) => (b[at] & 127) * 2097152 + (b[at + 1] & 127) * 16384 + (b[at + 2] & 127) * 128 + (b[at + 3] & 127);

/* ----------------------------------------------------------------- ID3 */

const FRAMES = { TIT2: 'title', TT2: 'title', TPE1: 'artist', TP1: 'artist', TALB: 'album', TAL: 'album', TDRC: 'year', TYER: 'year', TYE: 'year' };
// A zero was put after every FF
const join = bytes => bytes.filter((b, i) => !(b === 0 && i && bytes[i - 1] === 0xff));

function frameText(bytes) {
    const [kind] = bytes, text = bytes.subarray(1);
    const all = kind === 1 ? decode(text, text[0] === 0xfe && text[1] === 0xff ? 'utf-16be' : 'utf-16le') : kind === 2 ? decode(text, 'utf-16be') : kind === 3 ? decode(text, 'utf-8') : oldText(text);
    return all.split('\0').map(t => t.replace(/^\uFEFF/, '')).filter(Boolean).join(', ');
}

async function readID3(parts, tags) {
    const head = await parts.get(0, 10), version = head[3], joined = head[5] & 0x80, end = 10 + sevens(head, 6);
    let file = parts, at = 10;
    if (version < 4 && joined) { // the sizes are those without the zeros
        const bytes = join(Uint8Array.from(await parts.get(0, Math.min(end, 4 * WINDOW))));
        file = new Parts(async (from, to) => bytes.subarray(from, to), bytes.length);
    }
    if (head[5] & 0x40 && version > 2) {
        const more = await file.get(10, 4);
        at += version === 4 ? sevens(more, 0) : big(more, 0, 4) + 4;
    }
    const wide = version === 2 ? 6 : 10;
    for (let i = 0; i < MANY && at + wide < end; i++) {
        const frame = await file.get(at, wide);
        if (frame.length < wide || !frame[0]) break;
        const name = latin(frame.subarray(0, version === 2 ? 3 : 4));
        const size = version === 2 ? big(frame, 3, 3) : version === 4 ? sevens(frame, 4) : big(frame, 4, 4);
        const key = FRAMES[name], flags = frame[9];
        if (key && size > 1 && !(version === 4 ? flags & 0x0c : flags & 0xc0)) { // not packed or locked
            let bytes = await file.get(at + wide, Math.min(size, LONGEST));
            if (version === 4 && flags & 1) bytes = bytes.subarray(4);
            if (version === 4 && (flags & 2 || joined)) bytes = join(bytes);
            tags[key] ||= frameText(bytes);
        }
        at += wide + size;
    }
}

async function readID3v1(parts, tags) {
    const b = await parts.get(parts.size - 128, 128);
    if (latin(b.subarray(0, 3)) !== 'TAG') return;
    const text = (from, n) => { const t = b.subarray(from, from + n), end = t.indexOf(0); return oldText(end < 0 ? t : t.subarray(0, end)).trim(); };
    tags.title ||= text(3, 30);
    tags.artist ||= text(33, 30);
    tags.album ||= text(63, 30);
    tags.year ||= text(93, 4);
}

/* ------------------------------------------------- FLAC, Ogg and Opus */

const COMMENTS = { TITLE: 'title', ARTIST: 'artist', ALBUM: 'album', DATE: 'year', YEAR: 'year' };

async function readComments(parts, at, end, tags) {
    at += 4 + little(await parts.get(at, 4), 0); // who wrote it
    const count = little(await parts.get(at, 4), 0);
    at += 4;
    for (let i = 0; i < Math.min(count, MANY) && at + 4 < end; i++) {
        const size = little(await parts.get(at, 4), 0);
        const text = decode(await parts.get(at + 4, Math.min(size, LONGEST, end - at - 4)), 'utf-8'), eq = text.indexOf('=');
        const key = COMMENTS[text.slice(0, eq).toUpperCase()];
        if (key) tags[key] = tags[key] && key !== 'year' ? tags[key] + ', ' + text.slice(eq + 1) : text.slice(eq + 1);
        at += 4 + size;
    }
}

async function readFLAC(parts, tags) {
    for (let at = 4, i = 0; i < MANY; i++) {
        const head = await parts.get(at, 4), size = big(head, 1, 3);
        if (head.length < 4) return;
        if ((head[0] & 127) === 4) { await readComments(parts, at + 4, at + 4 + size, tags); return; }
        if (head[0] & 128) return;
        at += 4 + size;
    }
}

// The comments are the second packet. They may go over several pages.
async function readOgg(parts, tags) {
    const start = await parts.get(0, WINDOW), data = [];
    for (let at = 0; at + 27 < start.length && latin(start.subarray(at, at + 4)) === 'OggS';) {
        const count = start[at + 26], sizes = start.subarray(at + 27, at + 27 + count), size = sizes.reduce((sum, n) => sum + n, 0);
        data.push(start.subarray(at + 27 + count, at + 27 + count + size));
        at += 27 + count + size;
    }
    const all = new Uint8Array(data.reduce((sum, d) => sum + d.length, 0));
    data.reduce((at, d) => { all.set(d, at); return at + d.length; }, 0);
    const text = decode(all, 'windows-1252');
    const at = [['\x03vorbis', 7], ['OpusTags', 8]].map(([sign, n]) => text.indexOf(sign) < 0 ? -1 : text.indexOf(sign) + n).find(n => n > 0);
    if (at) await readComments(new Parts(async (from, to) => all.subarray(from, to), all.length), at, all.length, tags);
}

/* ----------------------------------------------------------------- MP4 */

const ATOMS = { '\xa9nam': 'title', '\xa9ART': 'artist', '\xa9alb': 'album', '\xa9day': 'year' };

async function* atoms(parts, at, end) {
    for (let i = 0; i < MANY && at + 8 <= end; i++) {
        const head = await parts.get(at, 16), size = big(head, 0, 4), long = size === 1;
        const whole = long ? big(head, 8, 8) : size || end - at;
        if (whole < 8) return;
        yield { name: latin(head.subarray(4, 8)), at: at + (long ? 16 : 8), end: Math.min(at + whole, end) };
        at += whole;
    }
}

async function readMP4(parts, tags, at = 0, end = parts.size, path = ['moov', 'udta', 'meta', 'ilst']) {
    for await (const atom of atoms(parts, at, end)) {
        if (atom.name !== path[0]) continue;
        if (path.length > 1) { await readMP4(parts, tags, atom.at + (path[0] === 'meta' ? 4 : 0), atom.end, path.slice(1)); return; }
        for await (const entry of atoms(parts, atom.at, atom.end)) {
            const key = ATOMS[entry.name];
            if (key && entry.end - entry.at > 16) tags[key] ||= decode(await parts.get(entry.at + 16, Math.min(entry.end - entry.at - 16, LONGEST)), 'utf-8');
        }
        return;
    }
}

/* ---------------------------------------------------------------------- */

// read(from, to) gives the bytes of a part of the file. What is not written in
// the song is '' in the answer.
export async function songTags(read, size) {
    const parts = new Parts(read, size), tags = { title: '', artist: '', album: '', year: '' }, head = await parts.get(0, 12);
    const sign = latin(head.subarray(0, 4));
    if (sign.startsWith('ID3')) await readID3(parts, tags);
    else if (sign === 'fLaC') await readFLAC(parts, tags);
    else if (sign === 'OggS') await readOgg(parts, tags);
    else if (latin(head.subarray(4, 8)) === 'ftyp') await readMP4(parts, tags);
    if (!tags.title && size > 128 && !['fLaC', 'OggS'].includes(sign)) await readID3v1(parts, tags);
    for (const key of Object.keys(tags)) tags[key] = tags[key].replace(/[\0-\x1f\x7f]+/g, ' ').trim();
    tags.year = (/\d{4}/.exec(tags.year) || [''])[0];
    return tags;
}
