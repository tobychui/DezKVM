package keymap

/*
	The layouts, as Windows and Linux know them

	Each has what the four rows of keys give without and with Shift, a blank
	where a key gives nothing. AltGr lists pairs: what the key gives without
	and with AltGr. In a pair such as é{ the first one needs Shift, and so does
	the second. Two signs mark the accent keys, which wait for the next
	letter:

	  †  an accent key everywhere
	  ‡  an accent key on Windows, a normal one on Linux

	Rows of the keys, the last ones are only on some keyboards:

	  Backquote 1 2 3 4 5 6 7 8 9 0 Minus Equal IntlYen
	  Q W E R T Y U I O P BracketLeft BracketRight
	  A S D F G H J K L Semicolon Quote Backslash
	  IntlBackslash Z X C V B N M Comma Period Slash IntlRo
*/

// US is the layout of the United States, which the computer has unless
// somebody chose another one.
var US = newLayout("us", "English (US)",
	[4]string{"`1234567890-=", "qwertyuiop[]", `asdfghjkl;'\`, " zxcvbnm,./"},
	[4]string{"~!@#$%^&*()_+", "QWERTYUIOP{}", `ASDFGHJKL:"|`, " ZXCVBNM<>?"}, "")

// Layouts are all layouts, in the order of their names after the US one.
var Layouts = []*Layout{
	US,
	newLayout("dk", "Danish",
		[4]string{"½1234567890+†´", "qwertyuiopå†¨", "asdfghjklæø'", "<zxcvbnm,.-"},
		[4]string{"§!\"#¤%&/()=?†`", "QWERTYUIOPÅ†^", "ASDFGHJKLÆØ*", ">ZXCVBNM;:_"},
		"2@ 3£ 4$ 7{ 8[ 9] 0} ´| e€ ¨†~ <\\ mµ"),
	newLayout("gb", "English (UK)",
		[4]string{"`1234567890-=", "qwertyuiop[]", "asdfghjkl;'#", `\zxcvbnm,./`},
		[4]string{"¬!\"£$%^&*()_+", "QWERTYUIOP{}", "ASDFGHJKL:@~", "|ZXCVBNM<>?"},
		"4€"),
	newLayout("us-intl", "English (US, international)",
		[4]string{"†`1234567890-=", "qwertyuiop[]", `asdfghjkl;†'\`, " zxcvbnm,./"},
		[4]string{"†~!@#$%†^&*()_+", "QWERTYUIOP{}", `ASDFGHJKL:†"|`, " ZXCVBNM<>?"},
		"5€ qä wå eé r® tþ yü uú ií oó pö [« ]» aá sß dð lø ;¶ zæ c© nñ mµ ,ç <Ç /¿"),
	newLayout("fr", "French",
		[4]string{"²&é\"'(-è_çà)=", "azertyuiop†^$", "qsdfghjklmù*", "<wxcvbn,;:!"},
		[4]string{" 1234567890°+", "AZERTYUIOP†¨£", "QSDFGHJKLM%µ", ">WXCVBN?./§"},
		"é‡~ \"# '{ ([ -| è‡` _\\ ç^ à@ )] =} e€ $¤"),
	newLayout("de", "German",
		[4]string{"†^1234567890ß†´", "qwertzuiopü+", "asdfghjklöä#", "<yxcvbnm,.-"},
		[4]string{"°!\"§$%&/()=?†`", "QWERTZUIOPÜ*", "ASDFGHJKLÖÄ'", ">YXCVBNM;:_"},
		"2² 3³ 7{ 8[ 9] 0} ß\\ q@ e€ +~ <| mµ"),
	newLayout("it", "Italian", // Windows has no key for ~ and `
		[4]string{"\\1234567890'ì", "qwertyuiopè+", "asdfghjklòàù", "<zxcvbnm,.-"},
		[4]string{"|!\"£$%&/()=?^", "QWERTYUIOPé*", "ASDFGHJKLç°§", ">ZXCVBNM;:_"},
		"e€ è[ +] é{ *} ò@ à#"),
	newLayout("jp", "Japanese",
		[4]string{" 1234567890-^¥", "qwertyuiop@[", "asdfghjkl;:]", ` zxcvbnm,./\`},
		[4]string{" !\"#$%&'() =~|", "QWERTYUIOP`{", "ASDFGHJKL+*}", " ZXCVBNM<>?_"}, ""),
	newLayout("no", "Norwegian",
		[4]string{`|1234567890+\`, "qwertyuiopå†¨", "asdfghjkløæ'", "<zxcvbnm,.-"},
		[4]string{"§!\"#¤%&/()=?†`", "QWERTYUIOPÅ†^", "ASDFGHJKLØÆ*", ">ZXCVBNM;:_"},
		"2@ 3£ 4$ 7{ 8[ 9] 0} \\†´ e€ ¨†~ mµ"),
	newLayout("pl", "Polish (programmers)",
		[4]string{"`1234567890-=", "qwertyuiop[]", `asdfghjkl;'\`, " zxcvbnm,./"},
		[4]string{"‡~!@#$%^&*()_+", "QWERTYUIOP{}", `ASDFGHJKL:"|`, " ZXCVBNM<>?"},
		"eę oó aą sś lł zż xź cć nń EĘ OÓ AĄ SŚ LŁ ZŻ XŹ CĆ NŃ"),
	newLayout("br", "Portuguese (Brazil, ABNT2)",
		[4]string{"'1234567890-=", "qwertyuiop†´[", "asdfghjklç†~]", `\zxcvbnm,.;/`},
		[4]string{"\"!@#$%†¨&*()_+", "QWERTYUIOP†`{", "ASDFGHJKLÇ†^}", "|ZXCVBNM<>:?"},
		"1¹ 2² 3³ 4£ 5¢ 6¬ =§ [ª ]º"),
	newLayout("es", "Spanish",
		[4]string{"º1234567890'¡", "qwertyuiop†`+", "asdfghjklñ†´ç", "<zxcvbnm,.-"},
		[4]string{"ª!\"·$%&/()=?¿", "QWERTYUIOP†^*", "ASDFGHJKLÑ†¨Ç", ">ZXCVBNM;:_"},
		`º\ 1| 2@ 3# 4‡~ 6¬ e€ `+"`[ +] ´{ ç}"),
	newLayout("se", "Swedish, Finnish",
		[4]string{"§1234567890+†´", "qwertyuiopå†¨", "asdfghjklöä'", "<zxcvbnm,.-"},
		[4]string{"½!\"#¤%&/()=?†`", "QWERTYUIOPÅ†^", "ASDFGHJKLÖÄ*", ">ZXCVBNM;:_"},
		"2@ 3£ 4$ 5€ 7{ 8[ 9] 0} +\\ e€ ¨†~ <| mµ"),
	newLayout("ch", "Swiss German",
		[4]string{"§1234567890'†^", "qwertzuiopü†¨", "asdfghjklöä$", "<yxcvbnm,.-"},
		[4]string{"°+\"*ç%&/()=?†`", "QWERTZUIOPè!", "ASDFGHJKLéà£", ">YXCVBNM;:_"},
		"2@ 3# 6¬ 7| 8¢ '†´ ^†~ e€ ü[ ¨] ä{ $} <\\"),
}

func init() {
	delete(Find("jp").keys, '¥') // the key with this sign gives \
}

// Find returns the layout with this ID, the US one if there is none.
func Find(id string) *Layout {
	for _, l := range Layouts {
		if l.ID == id {
			return l
		}
	}
	return US
}

// Known says whether there is a layout with this ID.
func Known(id string) bool { return Find(id).ID == id }

// The letters that an accent key makes, before and after
var accents = map[rune]string{
	'^':  "aâeêiîoôuûAÂEÊIÎOÔUÛ",
	'´':  "aáeéiíoóuúyýAÁEÉIÍOÓUÚYÝ",
	'`':  "aàeèiìoòuùAÀEÈIÌOÒUÙ",
	'¨':  "aäeëiïoöuüyÿAÄEËIÏOÖUÜ",
	'~':  "aãnñoõAÃNÑOÕ",
	'\'': "aáeéiíoóuúyýAÁEÉIÍOÓUÚYÝcçCÇ",
	'"':  "aäeëiïoöuüyÿAÄEËIÏOÖUÜ",
}

// polishTilde is what the ~ key makes in Poland.
const polishTilde = "eęoóaąsślłzżxźcćnńEĘOÓAĄSŚLŁZŻXŹCĆNŃ"
