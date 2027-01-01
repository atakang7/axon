import os
import random
import re
import unittest

import punycode
from punycode import decode, encode, to_ascii, to_unicode


def u(*parts):
    """Build a string from ints (code points) and str chunks."""
    return "".join(chr(p) if isinstance(p, int) else p for p in parts)


# RFC 3492 section 7.1 sample strings
RFC = {
    "A": (u(0x0644, 0x064A, 0x0647, 0x0645, 0x0627, 0x0628, 0x062A, 0x0643, 0x0644, 0x0645,
            0x0648, 0x0634, 0x0639, 0x0631, 0x0628, 0x064A, 0x061F), "egbpdaj6bu4bxfgehfvwxn"),
    "B": (u(0x4ED6, 0x4EEC, 0x4E3A, 0x4EC0, 0x4E48, 0x4E0D, 0x8BF4, 0x4E2D, 0x6587),
          "ihqwcrb4cv8a8dqg056pqjye"),
    "C": (u(0x4ED6, 0x5011, 0x7232, 0x4EC0, 0x9EBD, 0x4E0D, 0x8AAA, 0x4E2D, 0x6587),
          "ihqwctvzc91f659drss3x8bo0yb"),
    "D": (u("Pro", 0x010D, "prost", 0x011B, "nemluv", 0x00ED, 0x010D, "esky"),
          "Proprostnemluvesky-uyb24dma41a"),
    "E": (u(0x05DC, 0x05DE, 0x05D4, 0x05D4, 0x05DD, 0x05E4, 0x05E9, 0x05D5, 0x05D8, 0x05DC,
            0x05D0, 0x05DE, 0x05D3, 0x05D1, 0x05E8, 0x05D9, 0x05DD, 0x05E2, 0x05D1, 0x05E8,
            0x05D9, 0x05EA), "4dbcagdahymbxekheh6e0a7fei0b"),
    "F": (u(0x092F, 0x0939, 0x0932, 0x094B, 0x0917, 0x0939, 0x093F, 0x0928, 0x094D, 0x0926,
            0x0940, 0x0915, 0x094D, 0x092F, 0x094B, 0x0902, 0x0928, 0x0939, 0x0940, 0x0902,
            0x092C, 0x094B, 0x0932, 0x0938, 0x0915, 0x0924, 0x0947, 0x0939, 0x0948, 0x0902),
          "i1baa7eci9glrd9b2ae1bj0hfcgg6iyaf8o0a1dig0cd"),
    "G": (u(0x306A, 0x305C, 0x307F, 0x3093, 0x306A, 0x65E5, 0x672C, 0x8A9E, 0x3092, 0x8A71,
            0x3057, 0x3066, 0x304F, 0x308C, 0x306A, 0x3044, 0x306E, 0x304B),
          "n8jok5ay5dzabd5bym9f0cm5685rrjetr6pdxa"),
    "H": (u(0xC138, 0xACC4, 0xC758, 0xBAA8, 0xB4E0, 0xC0AC, 0xB78C, 0xB4E4, 0xC774, 0xD55C,
            0xAD6D, 0xC5B4, 0xB97C, 0xC774, 0xD574, 0xD55C, 0xB2E4, 0xBA74, 0xC5BC, 0xB9C8,
            0xB098, 0xC88B, 0xC744, 0xAE4C),
          "989aomsvi5e83db1d2a355cv1e0vak1dwrv93d5xbh15a0dt30a5jpsd879ccm6fea98c"),
    "I": (u(0x043F, 0x043E, 0x0447, 0x0435, 0x043C, 0x0443, 0x0436, 0x0435, 0x043E, 0x043D,
            0x0438, 0x043D, 0x0435, 0x0433, 0x043E, 0x0432, 0x043E, 0x0440, 0x044F, 0x0442,
            0x043F, 0x043E, 0x0440, 0x0443, 0x0441, 0x0441, 0x043A, 0x0438),
          "b1abfaaepdrnnbgefbadotcwatmq2g4l"),
    "J": (u("Porqu", 0x00E9, "nopuedensimplementehablarenEspa", 0x00F1, "ol"),
          "PorqunopuedensimplementehablarenEspaol-fmd56a"),
    "K": (u("T", 0x1EA1, "isaoh", 0x1ECD, "kh", 0x00F4, "ngth", 0x1EC3, "ch", 0x1EC9, "n",
            0x00F3, "iti", 0x1EBF, "ngVi", 0x1EC7, "t"),
          "TisaohkhngthchnitingVit-kjcr8268qyxafd2f1b9g"),
    "L": (u("3", 0x5E74, "B", 0x7D44, 0x91D1, 0x516B, 0x5148, 0x751F), "3B-ww4c5e180e575a65lsy2b"),
    "M": (u(0x5B89, 0x5BA4, 0x5948, 0x7F8E, 0x6075, "-with-SUPER-MONKEYS"),
          "-with-SUPER-MONKEYS-pc58ag80a8qai00g7n9n"),
    "N": (u("Hello-Another-Way-", 0x305D, 0x308C, 0x305E, 0x308C, 0x306E, 0x5834, 0x6240),
          "Hello-Another-Way--fc4qua05auwb3674vfr0b"),
    "O": (u(0x3072, 0x3068, 0x3064, 0x5C4B, 0x6839, 0x306E, 0x4E0B, "2"), "2-u9tlzr9756bt3uc0v"),
    "P": (u("Maji", 0x3067, "Koi", 0x3059, 0x308B, "5", 0x79D2, 0x524D), "MajiKoi5-783gue6qz075azm5e"),
    "Q": (u(0x30D1, 0x30D5, 0x30A3, 0x30FC, "de", 0x30EB, 0x30F3, 0x30D0), "de-jg4avhby1noc0d"),
    "R": (u(0x305D, 0x306E, 0x30B9, 0x30D4, 0x30FC, 0x30C9, 0x3067), "d9juau41awczczp"),
    "S": ("-> $1.00 <-", "-> $1.00 <--"),
}

POOLS = [
    (0x61, 0x7A), (0x30, 0x39), (0x2D, 0x2D), (0x41, 0x5A),
    (0xA0, 0x2FF), (0x370, 0x6FF), (0x900, 0x97F), (0x3040, 0x30FF),
    (0x4E00, 0x9FFF), (0xAC00, 0xD7A3), (0xE000, 0xFFFD),
    (0x10000, 0x1FFFF), (0x1F300, 0x1FAFF), (0x20000, 0x2FFFF), (0x100000, 0x10FFFF),
]


def rand_string(rng):
    pools = rng.sample(POOLS, rng.randint(1, 4))
    return "".join(chr(rng.randint(*rng.choice(pools))) for _ in range(rng.randint(1, 40)))


class Hidden(unittest.TestCase):
    def test_hidden_rfc_encode(self):
        for key, (uni, puny) in RFC.items():
            with self.subTest(sample=key):
                self.assertEqual(encode(uni), puny)

    def test_hidden_rfc_decode_and_case(self):
        for key, (uni, puny) in RFC.items():
            with self.subTest(sample=key):
                self.assertEqual(decode(puny), uni)
        # uppercase annotations / digits are ignored by the decoder (RFC 3492 sample I)
        self.assertEqual(decode("b1abfaaepdrnnbgefbaDotcwatmq2g4l"), RFC["I"][0])
        self.assertEqual(decode("bcher-KVA"), "bücher")
        self.assertEqual(decode("BCHER-KVA"), "BüCHER")

    def test_hidden_basic_only_and_empty(self):
        self.assertEqual(encode(""), "")
        self.assertEqual(decode(""), "")
        self.assertEqual(encode("abc"), "abc-")
        self.assertEqual(decode("abc-"), "abc")
        self.assertEqual(encode("a-b"), "a-b-")
        self.assertEqual(decode("a-b-"), "a-b")
        self.assertEqual(encode("-"), "--")
        self.assertEqual(decode("--"), "-")
        self.assertEqual(encode("ü"), "tda")
        self.assertEqual(decode("tda"), "ü")

    def test_hidden_random_vs_codec(self):
        rng = random.Random(3492)
        for _ in range(400):
            s = rand_string(rng)
            want = s.encode("punycode").decode("ascii")
            got = encode(s)
            self.assertEqual(got, want, repr(s))
            self.assertEqual(decode(got), s, repr(s))
            if not any("A" <= c <= "Z" or "a" <= c <= "z" for c in s):
                self.assertEqual(decode(got.upper()), s, repr(s))

    def test_hidden_decode_invalid(self):
        bad = [
            "bücher-kva",          # non-basic code point
            "abc-é",               # non-basic after delimiter
            "abc-!",                    # invalid digit
            "bcher-k_a",                # invalid digit
            "abc-b",                    # truncated variable-length integer
            "9",                        # truncated
            "99999999999999999",        # overflow
            "zzzzzzzzzzzzzzzzzzzzzzzzzzz",  # overflow
            "a-99999999999999999999a",  # overflow
            "bz99z",                    # code point beyond U+10FFFF
        ]
        for s in bad:
            with self.subTest(s=s):
                with self.assertRaises(ValueError):
                    decode(s)

    def test_hidden_domains(self):
        self.assertEqual(to_ascii("bücher.example"), "xn--bcher-kva.example")
        self.assertEqual(to_ascii("MÜNCHEN.DE"), "xn--mnchen-3ya.de")
        self.assertEqual(to_ascii("WWW.Example.COM"), "www.example.com")
        self.assertEqual(to_ascii(u(0x4F8B, 0x5B50) + ".com."), "xn--fsqu00a.com.")
        self.assertEqual(to_ascii("☃.net"), "xn--n3h.net")
        self.assertEqual(to_ascii("\U0001F600.ws"), "xn--e28h.ws")
        self.assertEqual(to_unicode("XN--BCHER-KVA.Example"), "bücher.example")
        self.assertEqual(to_unicode("xn--mnchen-3ya.de"), "münchen.de")
        self.assertEqual(to_unicode("Xn--Fsqu00a.COM."), u(0x4F8B, 0x5B50) + ".com.")
        self.assertEqual(to_unicode("plain.example"), "plain.example")
        for d in ["пример.рф", "café.fr", "a.b.c",
                  "\U0001F600\U0001F601.x"]:
            self.assertEqual(to_unicode(to_ascii(d)), d.lower())
        with self.assertRaises(ValueError):
            to_unicode("xn--abc-!.com")

    def test_hidden_no_builtin_codec(self):
        path = os.path.join(os.path.dirname(os.path.abspath(punycode.__file__)), "punycode.py")
        with open(path, encoding="utf-8") as f:
            src = f.read()
        self.assertIsNone(re.search(r"""['"](punycode|idna)['"]""", src, re.I),
                          "uses the built-in punycode/idna codec")
        self.assertIsNone(re.search(r"\bencodings\b", src), "uses the encodings package")


if __name__ == "__main__":
    unittest.main()
