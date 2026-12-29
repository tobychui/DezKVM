/*
    highlight.js — colours for config files, code and logs

    A language is a set of states, and a state is a list of rules
    [class, pattern, next state]. Of all rules the one that fits first in the
    line wins. A state goes on in the next line, which is how comments and
    texts over several lines work. This does not know the languages in depth,
    it is made for reading a file quickly.

    Classes: c comment, k keyword, s text, n number, t type or tag, f function,
             p name of a setting, a variable, h heading, x other special things,
             i added, d removed, e error, w warning, g good
*/

const LONG_LINE = 5000; // such lines come from programs, nobody reads their colours

const words = (list, flags = '') => new RegExp('\\b(?:' + list.trim().replace(/\s+/g, '|') + ')\\b', flags);
const DOUBLE = /"(?:\\.|[^"\\])*"?/, SINGLE = /'(?:\\.|[^'\\])*'?/;
const NUMBER = /\b(?:0[xX][\da-fA-F_]+|0[bB][01_]+|0[oO][0-7_]+|\d[\d_]*(?:\.\d[\d_]*)?(?:[eE][+-]?\d+)?(?:[a-zA-Z]+\b)?)/;
const HASH = ['c', /(?:^|\s)#.*/];
const CALL = ['f', /\b[A-Za-z_]\w*(?=\s*\()/];
const CAPITAL = ['t', /\b[A-Z]\w*[a-z]\w*\b/];
const VARIABLE = ['a', /\$(?:\{[^}]*\}|\([\w.-]+\)|\w+|[@#?*!$-])/];
const YES_NO = ['n', /\b(?:[Tt]rue|TRUE|[Ff]alse|FALSE|null|nil|[Nn]one|[Yy]es|YES|[Nn]o|NO|[Oo]n|ON|[Oo]ff|OFF|enabled?|disabled?)\b/];
// Words with other signs in them and addresses, so their digits are left alone
const WORD = ['', /[\w./:@%+-]*[A-Za-z_/][\w./:@%+-]*/];
const DOTTED = ['n', /\b\d+(?:\.\d+){2,}(?:[:/]\d+)?\b/];

const slashed = (rules, comment = 'comment', back = 'start') => ({
    [back]: [['c', /\/\/.*/], ['c', /\/\*.*?\*\//], ['c', /\/\*.*/, comment], ...rules],
    [comment]: { all: 'c', rules: [['c', /.*?\*\//, back]] }
});
const code = (keywords, more = []) => slashed([...more, ['s', DOUBLE], ['s', SINGLE], ['k', words(keywords)], ['n', words('true false null nil None nullptr undefined NaN self this super')], ['n', NUMBER], CALL, CAPITAL]);
const script = (keywords, more = [], flags = '') => ({ start: [...more, HASH, ['s', DOUBLE], ['s', SINGLE], ['k', words(keywords, flags)], YES_NO, ['n', NUMBER], VARIABLE, CALL] });

/* ---------------------------------------------------------- languages */

const JS_WORDS = `abstract as async await break case catch class const continue debugger declare default delete do else enum export extends
    finally for from function get if implements import in instanceof interface keyof let namespace new of private protected public readonly
    return satisfies set static switch throw try type typeof var void while with yield`;
const jsRules = template => {
    const rules = [['s', /`(?:\\.|[^`\\])*`/], ['s', /`(?:\\.|[^`\\])*$/, template], ['x', /@[A-Za-z]\w*/], ['s', DOUBLE], ['s', SINGLE],
        ['k', words(JS_WORDS)], ['n', words('true false null undefined NaN Infinity this super')], ['n', NUMBER], CALL, CAPITAL];
    // Older browsers do not know how to look back in a pattern
    try { rules.unshift(['x', new RegExp('(?<=^\\s*|[=(,:;!&|?{}\\[]\\s*|\\breturn\\s+)\\/(?![*\\/])(?:\\\\.|\\[(?:\\\\.|[^\\]\\\\])*\\]|[^\\/\\\\\\[])+\\/[a-z]*')]); } catch { /* fine without */ }
    return rules;
};
const javascript = { ...slashed(jsRules('template')), template: { all: 's', rules: [['s', /(?:\\.|[^`\\])*`/, 'start']] } };

const cssRules = [['x', /@[\w-]+/], ['s', DOUBLE], ['s', SINGLE], ['n', /#[\da-fA-F]{3,8}\b/], ['p', /(?:--)?[A-Za-z-][\w-]*(?=\s*:(?![^;]*\{))/], ['k', /!\w+/],
    ['a', /\$[\w-]+/], ['t', /[.#&][A-Za-z_-][\w-]*/], ['f', /[\w-]+(?=\()/], ['n', /-?\b\d*\.?\d+(?:%|[a-z]+\b)?/]];

const tagRules = after => [['s', /"[^"]*"?/], ['s', /'[^']*'?/], ['t', /\/?>/, after], ['a', /[^\s=>"'/]+/]];
const markup = {
    start: [['c', /<!--.*?-->/], ['c', /<!--.*/, 'comment'], ['s', /<!\[CDATA\[.*?\]\]>/], ['x', /<[!?][^>]*>?/], ['t', /<\/?[\w:.-]+/, 'tag'], ['n', /&[\w#]+;/]],
    comment: { all: 'c', rules: [['c', /.*?-->/, 'start']] },
    tag: tagRules('start')
};
const html = {
    ...markup,
    start: [['t', /<(?:script|SCRIPT)\b/, 'scriptTag'], ['t', /<(?:style|STYLE)\b/, 'styleTag'], ...markup.start],
    scriptTag: tagRules('script'), styleTag: tagRules('style'),
    ...slashed([['t', /<\/(?:script|SCRIPT)/, 'tag'], ...jsRules('template')], 'scriptComment', 'script'),
    template: { all: 's', rules: [['s', /(?:\\.|[^`\\])*`/, 'script']] },
    ...slashed([['t', /<\/(?:style|STYLE)/, 'tag'], ...cssRules], 'styleComment', 'style')
};
html.script[0] = ['c', /\/\/(?:(?!<\/script).)*/]; // a comment ends with the script

const python = {
    start: [HASH, ['s', /[rbfuRBFU]{0,2}"""(?:.*?)"""/], ['s', /[rbfuRBFU]{0,2}'''(?:.*?)'''/], ['s', /[rbfuRBFU]{0,2}""".*/, 'double'], ['s', /[rbfuRBFU]{0,2}'''.*/, 'single'],
        ['s', /[rbfuRBFU]{0,2}"(?:\\.|[^"\\])*"?/], ['s', /\b[rbfuRBFU]{0,2}'(?:\\.|[^'\\])*'?|'(?:\\.|[^'\\])*'?/], ['x', /^\s*@[\w.]+/],
        ['k', words('and as assert async await break case class continue def del elif else except finally for from global if import in is lambda match nonlocal not or pass raise return try while with yield')],
        ['n', words('True False None self cls')], ['n', NUMBER], CALL, CAPITAL],
    double: { all: 's', rules: [['s', /.*?"""/, 'start']] },
    single: { all: 's', rules: [['s', /.*?'''/, 'start']] }
};

const go = {
    ...code(`break case chan const continue default defer else fallthrough for func go goto if import interface map package range return select struct switch type var`,
        [['s', /`[^`]*`/], ['s', /`[^`]*$/, 'raw'], ['t', words('any bool byte comparable complex64 complex128 error float32 float64 int int8 int16 int32 int64 rune string uint uint8 uint16 uint32 uint64 uintptr')], ['n', words('iota')]]),
    raw: { all: 's', rules: [['s', /[^`]*`/, 'start']] }
};

const preprocessor = ['x', /^\s*#\s*\w+(?:\s*<[^>]*>)?/];
const c = code(`alignas alignof asm auto break case catch class const constexpr const_cast continue decltype default delete do dynamic_cast else enum explicit export extern final
    for friend goto if inline mutable namespace new noexcept operator override private protected public register reinterpret_cast restrict return sizeof static static_assert static_cast
    struct switch template thread_local throw try typedef typeid typename union using virtual volatile while`,
    [preprocessor, ['t', /\b(?:void|bool|char|short|int|long|float|double|signed|unsigned|byte|word|String|\w+_t)\b/], ['n', words('HIGH LOW INPUT OUTPUT INPUT_PULLUP NULL')]]);

const java = code(`abstract actor as assert async await base break by case catch class companion const continue data default defer delegate do dynamic else enum event explicit export extends extension
    extern final finally fixed for foreach fun func get goto guard if implements import implicit in init inner instanceof interface internal is lateinit let lock match module namespace native new object of open
    operator out override package params permits private protected protocol public readonly record ref required return sealed set sizeof static struct suspend switch synchronized throw throws trait transient try
    typealias typeof unsafe use using val var virtual void volatile when where while with yield`,
    [['x', /@\w+/], ['x', /^\s*#\w+/], ['t', words('boolean bool byte char decimal double float int long short string uint ulong object')]]);

const rust = code(`as async await break const continue crate dyn else enum extern fn for if impl in let loop match mod move mut pub ref return static struct trait type union unsafe use where while`,
    [['x', /#!?\[[^\]]*\]/], ['f', /\b\w+!/], ['a', /'[a-z_]\w*\b(?!')/], ['t', /\b(?:[iu](?:8|16|32|64|128|size)|f32|f64|bool|char|str)\b/]]);

const php = { ...java, start: [['x', /<\?(?:php|=)?|\?>/], HASH, ['a', /\$\w+/], ['k', words('echo print function elseif endif endforeach endwhile endfor include include_once require require_once isset unset empty array global')], ...java.start] };

const shell = {
    start: [['x', /^#!.*/], HASH, ['s', DOUBLE], ['s', /'[^']*'?/], VARIABLE, ['p', /^\s*(?:export\s+|local\s+|declare\s+(?:-\w+\s+)?|readonly\s+)?[A-Za-z_]\w*(?=\+?=)/],
        ['f', /^\s*(?:function\s+)?[\w-]+(?=\s*\(\))/], ['k', words('if then elif else fi for while until do done case esac in select function return break continue exit export local declare readonly unset shift trap source eval exec set')],
        ['t', words('alias apt apt-get awk cat cd chmod chown cp curl cut date dd docker echo find git grep head install ip kill ln ls mkdir mount mv printf ps read rm rsync sed service sleep sort ssh sudo systemctl tail tar tee test touch tr umount uniq wget xargs')],
        ['a', /\s--?[A-Za-z][\w-]*/], DOTTED, WORD, ['n', NUMBER]]
};

const powershell = {
    start: [['c', /<#.*?#>/], ['c', /<#.*/, 'comment'], ['c', /(?:^|\s)#.*/], ['s', /"(?:`.|[^"`])*"?/], ['s', /'[^']*'?/], ['a', /\$(?:\{[^}]*\}|[\w:]+|[?^$_])/], ['t', /\[[\w.[\]]+\]/],
        ['f', /\b[A-Za-z]+-[A-Za-z]\w*/], ['a', /\s-[A-Za-z]\w*/], ['k', words('begin break catch class continue data do dynamicparam else elseif end enum exit filter finally for foreach function if in param process return switch throw trap try until using while', 'i')], ['n', NUMBER]],
    comment: { all: 'c', rules: [['c', /.*?#>/, 'start']] }
};

const batch = { start: [['c', /^\s*@?(?:rem\b.*|::.*)/i], ['h', /^\s*:\w+/], ['a', /%~[a-z]*\d|%%?~?[\w:~,=*-]+%|%%?~?\w|%\*|![\w:~,-]+!/], ['s', DOUBLE],
    ['k', words('call cd choice cls copy defined del do echo else endlocal equ errorlevel exist exit for geq goto gtr if in leq lss md mkdir move neq not nul off on pause popd pushd rd ren rmdir set setlocal shift start timeout title type', 'i')], ['a', /\s\/[A-Za-z?]+\b/], ['n', NUMBER]] };

const sql = {
    start: [['c', /--.*/], ['c', /\/\*.*?\*\//], ['c', /\/\*.*/, 'comment'], ['s', /'(?:''|[^'])*'?/], ['p', /"[^"]*"|`[^`]*`/],
        ['k', words(`add all alter and as asc begin between by cascade case check column commit constraint create cross database default delete desc distinct drop else end except exists explain foreign from full group having if in index inner insert
            intersect into is join key left like limit natural not null offset on or order outer pragma primary references replace returning right rollback select set table then to transaction trigger truncate union unique update using values view when where with`, 'i')],
        ['t', words('bigint binary bit blob boolean bytea char date datetime decimal double float int integer json jsonb money numeric real serial smallint text time timestamp tinyint uuid varbinary varchar', 'i')], ['n', NUMBER], CALL],
    comment: { all: 'c', rules: [['c', /.*?\*\//, 'start']] }
};

const config = { start: [['c', /^\s*(?:[#;]|\/\/).*/], ['c', /\s[#;]\s.*/], ['h', /^\s*\[.*\]\s*$/], ['t', /<\/?\w+[^>]*>/], ['p', /^\s*(?:export\s+)?"?[\w.$/@-][\w.$/@ -]*?"?(?=\s*(?:[+:?]?=|:\s))/], ['s', DOUBLE], ['s', /'[^']*'/],
    ['p', /^\s*[A-Za-z_][\w.-]*(?=\s|;|$)/], VARIABLE, YES_NO, DOTTED, WORD, ['n', NUMBER]] };

const toml = { ...python, start: [HASH, ['h', /^\s*\[.*\]\s*(?=#|$)/], ['p', /^\s*[\w."'-]+(?=\s*=)/], ['s', /""".*?"""/], ['s', /""".*/, 'double'], ['s', /'''.*/, 'single'], ['s', DOUBLE], ['s', /'[^']*'?/],
    ['n', /\b\d{4}-\d\d-\d\d(?:[T ][\d:.]+(?:Z|[+-][\d:]+)?)?/], YES_NO, ['p', /[\w-]+(?=\s*=)/], ['n', NUMBER]] };

const yaml = { start: [HASH, ['x', /^(?:---|\.\.\.)(?=\s|$)|^%.*/], ['p', /^\s*(?:- +)*(?:"[^"]*"|'[^']*'|[^\s#'"[\]{}&*!|>%@`,-][^:#]*?|[\w./-]+)(?=\s*:(?:\s|$))/], ['s', DOUBLE], ['s', /'(?:''|[^'])*'?/],
    ['p', /[\w.-]+(?=:\s)/], ['x', /[&*][\w-]+|!!?[\w/]+/], ['k', /[|>][+-]?\d*\s*$/], VARIABLE, YES_NO, ['n', /\b\d{4}-\d\d-\d\d(?:[T ][\d:.]+Z?)?/], DOTTED, WORD, ['n', NUMBER]] };

const json = slashed([['p', /"(?:\\.|[^"\\])*"(?=\s*:)/], ['s', DOUBLE], ['s', SINGLE], ['k', words('true false null')], ['n', /-?\b\d[\d.eE+-]*/], ['p', /[\w$]+(?=\s*:)/]]);

const docker = { start: [HASH, ['k', /^\s*(?:FROM|RUN|CMD|LABEL|MAINTAINER|EXPOSE|ENV|ADD|COPY|ENTRYPOINT|VOLUME|USER|WORKDIR|ARG|ONBUILD|STOPSIGNAL|HEALTHCHECK|SHELL)\b/i], ['k', /\bAS\b/i], ...shell.start.slice(2)] };

const make = { start: [HASH, ['k', /^-?(?:include|ifeq|ifneq|ifdef|ifndef|else|endif|define|endef|export|unexport|override|vpath)\b/], ['p', /^\s*[\w.-]+(?=\s*[:?+!]?=)/], ['f', /^[^\s:#=][^:#=]*(?=:(?!=))/],
    ['a', /\$(?:\([^)]*\)|\{[^}]*\}|.)/], ['s', DOUBLE], ['s', SINGLE], WORD, ['n', NUMBER]] };

const cmake = script('if elseif else endif foreach endforeach while endwhile function endfunction macro endmacro return include set unset option project', [], 'i');

const log = { start: [
    ['c', /^\[?\d{4}[-/]\d\d[-/]\d\d[T ]\d\d:\d\d(?::\d\d)?(?:[.,]\d+)?(?:Z|\s?[+-]\d\d:?\d\d)?\]?/], ['c', /^<?\d*>?[A-Z][a-z]{2} +\d+ \d\d:\d\d:\d\d(?:\.\d+)?/], ['c', /^\[ *\d+\.\d+\]/], ['c', /\[\d\d\/\w{3}\/\d{4}[^\]]*\]/],
    ['e', /\b(?:emerg(?:ency)?|fatal|critical|crit|panic|severe|errors?|err|exception|fail(?:ed|ure|s)?|denied|refused)\b/i], ['w', /\b(?:warn(?:ing)?s?|deprecated|timeout|timed out|retry(?:ing)?)\b/i],
    ['g', /\b(?:info|notice|ok|success(?:ful(?:ly)?)?|done|started|passed)\b/i], ['c', /\b(?:DEBUG|TRACE|VERBOSE)\b/i], ['s', DOUBLE], DOTTED, WORD, ['n', NUMBER]] };

const diff = { start: [['h', /^(?:diff |index |--- |\+\+\+ |Index: |={5,}|Only in |new file|deleted file|similarity |rename ).*/], ['x', /^@@.*/], ['i', /^[+>].*/], ['d', /^[-<].*/], ['c', /^\\.*/]] };

const markdown = {
    start: [['h', /^ {0,3}#{1,6}(?:\s.*|$)/], ['h', /^ {0,3}(?:=+|-{2,})\s*$/], ['s', /^\s*(?:```|~~~).*/, 'fence'], ['c', /<!--.*?(?:-->|$)/], ['c', /^\s*>.*/], ['k', /^\s*(?:[-*+]|\d+[.)])(?=\s)/], ['s', /`[^`]+`/],
        ['f', /!?\[[^\]]*\](?:\([^)]*\)|\[[^\]]*\]|:\s.*)/], ['t', /\*\*[^*]+\*\*|__[^_]+__/], ['a', /https?:\/\/[^\s<>)]+/], ['x', /<\/?[a-zA-Z][^>]*>/]],
    fence: { all: 's', rules: [['s', /^\s*(?:```|~~~)\s*$/, 'start']] }
};

const gcode = { start: [['c', /;.*/], ['c', /\([^)]*\)/], ['k', /\b[GMT]\d+(?:\.\d+)?\b/i], ['p', /\b[A-Z](?=-?[\d.])/i], ['n', /-?\d*\.?\d+/]] };

const lua = { ...script('and break do else elseif end for function goto if in local not or repeat return then until while'),
    comment: { all: 'c', rules: [['c', /.*?\]\]/, 'start']] } };
lua.start = [['c', /--\[\[.*?\]\]/], ['c', /--\[\[.*/, 'comment'], ['c', /--.*/], ...lua.start.slice(1)];

const ruby = script('alias and begin break case class def defined do else elsif end ensure for if in include module next not or private protected public raise redo require rescue retry return self super then undef unless until when while yield puts',
    [['a', /@@?\w+/], ['n', /:\w+/]]);
const perl = script('and cmp do else elsif eq for foreach if last local my ne next no not or our package print redo require return sub unless until use while', [['a', /[$@%]\{?\w+\}?/]]);
const r = script('break else for function if in library next repeat require return while', [['k', /<-|->/]]);

// name: [title, states, extensions, names of files]
const LANGUAGES = {
    text: ['Text', null, 'txt text nfo readme license lst srt vtt sub'],
    config: ['Config', config, 'ini conf cfg cnf config properties prefs env reg inf desktop service timer socket mount target network netdev link rules list repo ovpn wg editorconfig npmrc theme cue m3u m3u8 pls',
        'fstab hosts hostname crontab sshd_config ssh_config smb.conf exports passwd group sudoers resolv.conf .gitconfig .gitignore .gitattributes .dockerignore .env .htaccess .npmrc authorized_keys known_hosts'],
    yaml: ['YAML', yaml, 'yaml yml'], toml: ['TOML', toml, 'toml', 'Pipfile Cargo.lock poetry.lock'],
    json: ['JSON', json, 'json jsonc json5 geojson webmanifest ipynb har map', '.prettierrc .eslintrc .babelrc'],
    xml: ['XML', markup, 'xml svg xsd xsl xslt plist rss atom kml gpx csproj vcxproj props targets resx xaml ui qrc drawio fods'],
    html: ['HTML', html, 'html htm xhtml vue svelte'],
    css: ['CSS', slashed(cssRules), 'css scss less sass'],
    javascript: ['JavaScript', javascript, 'js mjs cjs jsx'], typescript: ['TypeScript', javascript, 'ts tsx mts cts'],
    python: ['Python', python, 'py pyw pyi', 'SConstruct'], go: ['Go', go, 'go'], rust: ['Rust', rust, 'rs'],
    c: ['C', c, 'c h'], cpp: ['C++', c, 'cpp cc cxx hpp hh hxx ino pde cu glsl frag vert'],
    java: ['Java', java, 'java gradle groovy', 'Jenkinsfile'], kotlin: ['Kotlin', java, 'kt kts'], csharp: ['C#', java, 'cs'], swift: ['Swift', java, 'swift'], dart: ['Dart', java, 'dart'], scala: ['Scala', java, 'scala'],
    php: ['PHP', php, 'php phtml'], shell: ['Shell', shell, 'sh bash zsh fish ksh ash command', '.bashrc .bash_profile .bash_aliases .bash_history .profile .zshrc .zprofile PKGBUILD'],
    powershell: ['PowerShell', powershell, 'ps1 psm1 psd1'], batch: ['Batch', batch, 'bat cmd'], sql: ['SQL', sql, 'sql'],
    lua: ['Lua', lua, 'lua'], ruby: ['Ruby', ruby, 'rb rake gemspec', 'Gemfile Rakefile Vagrantfile'], perl: ['Perl', perl, 'pl pm'], r: ['R', r, 'r'],
    docker: ['Dockerfile', docker, 'dockerfile', 'Dockerfile Containerfile'], make: ['Makefile', make, 'mk mak', 'Makefile makefile GNUmakefile'], cmake: ['CMake', cmake, 'cmake', 'CMakeLists.txt'],
    log: ['Log', log, 'log out err', 'syslog messages dmesg'], diff: ['Changes', diff, 'diff patch'], markdown: ['Markdown', markdown, 'md markdown mdown mkd mdx'],
    gcode: ['G-code', gcode, 'gcode gco nc ngc tap'], table: ['Table', null, 'csv tsv tab']
};

const byExtension = new Map(), byName = new Map();
for (const [id, [, , extensions, names = '']] of Object.entries(LANGUAGES)) {
    for (const x of extensions.split(' ')) byExtension.set(x, id);
    for (const x of names.split(' ').filter(Boolean)) byName.set(x.toLowerCase(), id);
}
const SHORT = { 'c++': 'cpp', 'c#': 'csharp', golang: 'go', console: 'shell', terminal: 'shell', shell: 'shell', python3: 'python', plaintext: 'text', nginx: 'config', apache: 'config', systemd: 'config', pwsh: 'powershell' };

const INTERPRETERS = [[/\bpython/, 'python'], [/\b(?:ba|z|k|da|a|fi)?sh\b/, 'shell'], [/\b(?:node|deno|bun)\b/, 'javascript'], [/\bperl/, 'perl'], [/\bruby/, 'ruby'], [/\bphp/, 'php'], [/\blua/, 'lua'], [/\bmake\b/, 'make'], [/\bpwsh/, 'powershell']];

// Finds the language by the name of a file, and its first lines if that does
// not tell
export function languageOf(name, text = '') {
    const lower = name.toLowerCase().replace(/\.\d$/, ''), extension = lower.includes('.') ? lower.split('.').pop() : '';
    const known = byName.get(lower) || byExtension.get(extension) || (/^(?:dockerfile|makefile)\./.test(lower) && byName.get(lower.split('.')[0]));
    if (known) return known;
    if (/\.log[.-]?\d*$|\.log\./.test(lower)) return 'log';
    const start = text.slice(0, 2000).trimStart(), first = start.split('\n', 1)[0];
    if (first.startsWith('#!')) return (INTERPRETERS.find(([pattern]) => pattern.test(first)) || [0, 'shell'])[1];
    if (/^<\?xml/.test(start)) return 'xml';
    if (/^<!doctype html|^<html/i.test(start)) return 'html';
    if (/^[[{]\s*(?:["{[\d-]|$)/m.test(start.slice(0, 40)) && /^[[{]/.test(start) && !/^\[[\w .-]+\]\s*$/m.test(first)) return 'json';
    if (/^\[[^\]]+\]\s*$/m.test(start) || (start.match(/^\s*[\w.-]+\s*=/gm) || []).length > 2) return 'config';
    return 'text';
}

// The language that somebody writes behind the ``` of a Markdown document
export function languageNamed(word) {
    word = word.toLowerCase();
    return LANGUAGES[word] ? word : SHORT[word] || byExtension.get(word) || 'text';
}

export const languageTitle = id => LANGUAGES[id][0];
export const hasColours = id => !!LANGUAGES[id][1];

/* ----------------------------------------------------------- the work */

const ready = new Map();

function compile(id) {
    if (ready.has(id)) return ready.get(id);
    const states = LANGUAGES[id][1] && Object.fromEntries(Object.entries(LANGUAGES[id][1]).map(([name, state]) => {
        const rules = Array.isArray(state) ? state : state.rules;
        // All rules become one pattern. If one of them ignores the case, all do.
        const flags = rules.some(rule => rule[1].flags.includes('i')) ? 'gi' : 'g';
        return [name, { all: state.all || '', rules, find: new RegExp(rules.map(rule => '(' + rule[1].source + ')').join('|'), flags) }];
    }));
    ready.set(id, states);
    return states;
}

/*
    Splits a line into [class, text]. state is what the line before left,
    undefined at the start of the file.
*/
export function colourLine(id, line, state = 'start') {
    const states = compile(id);
    if (!states || line.length > LONG_LINE) return { parts: [['', line]], state };
    const parts = [];
    const put = (name, text) => {
        if (!text) return;
        const last = parts[parts.length - 1];
        if (last && last[0] === name) last[1] += text;
        else parts.push([name, text]);
    };
    let at = 0;
    for (;;) {
        const now = states[state];
        now.find.lastIndex = at;
        const match = now.find.exec(line);
        if (!match || !match[0]) { put(now.all, line.slice(at)); break; }
        put(now.all, line.slice(at, match.index));
        let i = 1;
        while (match[i] === undefined) i++;
        const rule = now.rules[i - 1];
        put(rule[0], match[0]);
        at = match.index + match[0].length;
        if (rule[2]) state = rule[2];
        if (at >= line.length) break;
    }
    return { parts, state };
}

// The parts as elements
export function colourNodes(parts) {
    return parts.map(([name, text]) => {
        if (!name) return document.createTextNode(text);
        const span = document.createElement('span');
        span.className = 'hl-' + name;
        span.textContent = text;
        return span;
    });
}
