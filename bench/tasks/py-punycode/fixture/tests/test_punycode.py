import unittest

from punycode import encode, decode


class TestPunycode(unittest.TestCase):
    def test_single_char(self):
        self.assertEqual(encode("bücher"), "bcher-kva")
        self.assertEqual(decode("bcher-kva"), "bücher")


if __name__ == "__main__":
    unittest.main()
