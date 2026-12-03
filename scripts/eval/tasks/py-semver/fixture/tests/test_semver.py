import unittest

from semver import compare, latest


class TestSemver(unittest.TestCase):
    def test_core(self):
        self.assertEqual(compare("1.2.3", "1.2.4"), -1)
        self.assertEqual(compare("2.0.0", "1.9.9"), 1)

    def test_latest(self):
        self.assertEqual(latest(["1.0.0", "1.1.0", "0.9.0"]), "1.1.0")


if __name__ == "__main__":
    unittest.main()
