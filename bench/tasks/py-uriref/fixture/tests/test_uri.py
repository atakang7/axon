import unittest

from uri import resolve


class TestUri(unittest.TestCase):
    def test_sibling_page(self):
        self.assertEqual(resolve("http://example.com/docs/intro.html", "setup.html"),
                         "http://example.com/docs/setup.html")


if __name__ == "__main__":
    unittest.main()
