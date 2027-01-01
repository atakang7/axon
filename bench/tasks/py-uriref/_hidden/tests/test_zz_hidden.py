import os
import re
import unittest

import uri
from uri import normalize, remove_dot_segments, resolve

BASE = "http://a/b/c/d;p?q"

NORMAL = {
    "g:h": "g:h",
    "g": "http://a/b/c/g",
    "./g": "http://a/b/c/g",
    "g/": "http://a/b/c/g/",
    "/g": "http://a/g",
    "//g": "http://g",
    "?y": "http://a/b/c/d;p?y",
    "g?y": "http://a/b/c/g?y",
    "#s": "http://a/b/c/d;p?q#s",
    "g#s": "http://a/b/c/g#s",
    "g?y#s": "http://a/b/c/g?y#s",
    ";x": "http://a/b/c/;x",
    "g;x": "http://a/b/c/g;x",
    "g;x?y#s": "http://a/b/c/g;x?y#s",
    "": "http://a/b/c/d;p?q",
    ".": "http://a/b/c/",
    "./": "http://a/b/c/",
    "..": "http://a/b/",
    "../": "http://a/b/",
    "../g": "http://a/b/g",
    "../..": "http://a/",
    "../../": "http://a/",
    "../../g": "http://a/g",
}

ABNORMAL = {
    "../../../g": "http://a/g",
    "../../../../g": "http://a/g",
    "/./g": "http://a/g",
    "/../g": "http://a/g",
    "g.": "http://a/b/c/g.",
    ".g": "http://a/b/c/.g",
    "g..": "http://a/b/c/g..",
    "..g": "http://a/b/c/..g",
    "./../g": "http://a/b/g",
    "./g/.": "http://a/b/c/g/",
    "g/./h": "http://a/b/c/g/h",
    "g/../h": "http://a/b/c/h",
    "g;x=1/./y": "http://a/b/c/g;x=1/y",
    "g;x=1/../y": "http://a/b/c/y",
    "g?y/./x": "http://a/b/c/g?y/./x",
    "g?y/../x": "http://a/b/c/g?y/../x",
    "g#s/./x": "http://a/b/c/g#s/./x",
    "g#s/../x": "http://a/b/c/g#s/../x",
    "http:g": "http:g",
}


class Hidden(unittest.TestCase):
    def test_hidden_rfc_normal_examples(self):
        for ref, want in NORMAL.items():
            self.assertEqual(resolve(BASE, ref), want, ref)

    def test_hidden_rfc_abnormal_examples(self):
        for ref, want in ABNORMAL.items():
            self.assertEqual(resolve(BASE, ref), want, ref)

    def test_hidden_remove_dot_segments(self):
        cases = {
            "/a/b/c/./../../g": "/a/g",
            "mid/content=5/../6": "mid/6",
            "/..": "/",
            "/.": "/",
            ".": "",
            "..": "",
            "../a": "a",
            "./a/b": "a/b",
            "/a/b/..": "/a/",
            "/a/b/.": "/a/b/",
            "/a/..b/.c": "/a/..b/.c",
            "": "",
        }
        for p, want in cases.items():
            self.assertEqual(remove_dot_segments(p), want, p)

    def test_hidden_base_without_path(self):
        self.assertEqual(resolve("http://a", "g"), "http://a/g")
        self.assertEqual(resolve("http://a", "../g"), "http://a/g")
        self.assertEqual(resolve("http://a", "."), "http://a/")
        self.assertEqual(resolve("http://a", ""), "http://a")
        self.assertEqual(resolve("http://a", "?y"), "http://a?y")
        self.assertEqual(resolve("http://a?x", "#f"), "http://a?x#f")
        self.assertEqual(resolve("file:///a/b", "c"), "file:///a/c")
        self.assertEqual(resolve("file:///a/b", "//h/x/../y"), "file://h/y")

    def test_hidden_query_fragment_edges(self):
        self.assertEqual(resolve("http://a/b?q", "?"), "http://a/b?")
        self.assertEqual(resolve("http://a/b?q#f", ""), "http://a/b?q")
        self.assertEqual(resolve("http://a/b", "#"), "http://a/b#")
        self.assertEqual(resolve("http://a/b", "?#"), "http://a/b?#")
        self.assertEqual(resolve("http://a/b?", ""), "http://a/b?")
        self.assertEqual(resolve("http://a/b?", "#f"), "http://a/b?#f")
        self.assertEqual(resolve("http://a/b/c?q", "d?x?y#z#w"), "http://a/b/d?x?y#z#w")
        self.assertEqual(resolve("http://a/b/c", "https://x/p/../q?r"), "https://x/q?r")

    def test_hidden_normalize(self):
        cases = {
            "HTTP://www.Example.com/%7euser/a/./b/../c%3a": "http://www.example.com/~user/a/c%3A",
            "http://a/%41%2f%2F": "http://a/A%2F%2F",
            "http://User@Example.COM:80/": "http://User@example.com:80/",
            "http://a/b?%7e/./x#%2d": "http://a/b?~/./x#-",
            "HTTPS://EXAMPLE.org/a/../%5b%5D": "https://example.org/%5B%5D",
            "http://a/b%20c/%2e%2E/d": "http://a/d",
            "http://example.com": "http://example.com",
        }
        for u, want in cases.items():
            self.assertEqual(normalize(u), want, u)

    def test_hidden_no_urllib(self):
        with open(os.path.join(os.path.dirname(uri.__file__), "uri.py"), encoding="utf-8") as fh:
            src = fh.read()
        pat = r"^\s*(import|from)\s+urllib\b|^\s*import\s.*\burllib\b|(__import__|import_module)\(\s*['\"]urllib"
        self.assertIsNone(re.search(pat, src, re.M))


if __name__ == "__main__":
    unittest.main()
