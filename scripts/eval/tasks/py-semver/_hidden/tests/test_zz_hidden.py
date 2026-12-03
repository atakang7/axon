import unittest

from semver import compare, latest, parse

ORDER = ["1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-alpha.beta", "1.0.0-beta", "1.0.0-beta.2",
         "1.0.0-beta.11", "1.0.0-rc.1", "1.0.0", "1.0.1", "1.1.0", "1.10.0", "2.0.0"]
VALID = ["0.0.4", "1.2.3", "10.20.30", "1.1.2-prerelease+meta", "1.1.2+meta", "1.1.2+meta-valid",
         "1.0.0-alpha", "1.0.0-alpha.beta.1", "1.0.0-alpha0.valid", "1.0.0-alpha.0valid",
         "1.0.0-rc.1+build.1", "2.0.0-rc.1+build.123", "1.2.3-beta", "10.2.3-DEV-SNAPSHOT",
         "1.2.3-SNAPSHOT-123", "2.0.0+build.1848", "2.0.1-alpha.1227", "1.0.0-0A.is.legal",
         "1.0.0-x-y-z.--", "1.0.0+0.build.1-rc.10000aaa-kk-0.1", "99999999999999999999999.999999999999999999.99999999999999999",
         "1.0.0-0a", "1.2.3----RC-SNAPSHOT.12.9.1--.12+788"]
INVALID = ["1", "1.2", "1.2.3-0123", "1.2.3-0123.0123", "1.1.2+.123", "+invalid", "-invalid",
           "-invalid+invalid", "alpha", "1.2.3.DEV", "1.2-SNAPSHOT", "1.0.0-alpha..1", "1.0.0-alpha_beta",
           "01.1.1", "1.01.1", "1.1.01", "1.2.3+", "1.2.3-", "v1.2.3", " 1.2.3", "1.2.3 ", "1.0.0+meta+meta",
           "9.8.7-whatever+meta+meta", "1.2.31.2.3----RC-SNAPSHOT.12.09.1--..12+788", "", "1.0.0-01"]


class TestHidden(unittest.TestCase):
    def test_hidden_spec_order(self):
        for i in range(len(ORDER) - 1):
            self.assertEqual(compare(ORDER[i], ORDER[i + 1]), -1, ORDER[i] + " < " + ORDER[i + 1])
            self.assertEqual(compare(ORDER[i + 1], ORDER[i]), 1, ORDER[i + 1] + " > " + ORDER[i])

    def test_hidden_build_ignored(self):
        self.assertEqual(compare("1.0.0+a", "1.0.0+b"), 0)
        self.assertEqual(compare("1.0.0-rc.1+x", "1.0.0-rc.1"), 0)

    def test_hidden_numeric_vs_alpha(self):
        self.assertEqual(compare("1.0.0-1", "1.0.0-a"), -1)
        self.assertEqual(compare("1.0.0-0a", "1.0.0-1"), 1)
        self.assertEqual(compare("1.0.0-a.1", "1.0.0-a.1.0"), -1)

    def test_hidden_valid(self):
        for v in VALID:
            parse(v)

    def test_hidden_invalid(self):
        for v in INVALID:
            with self.assertRaises(ValueError, msg=repr(v)):
                parse(v)

    def test_hidden_big_numbers(self):
        self.assertEqual(compare("99999999999999999999999.0.0", "99999999999999999999998.0.0"), 1)

    def test_hidden_latest(self):
        self.assertEqual(latest(["1.0.0-rc.1", "1.0.0", "1.0.0-beta.11", "v2.0.0", "01.0.0"]), "1.0.0")
        self.assertIsNone(latest(["x", "1.2"]))
        self.assertEqual(latest(["1.0.0-beta.2", "1.0.0-beta.11"]), "1.0.0-beta.11")


if __name__ == "__main__":
    unittest.main()
