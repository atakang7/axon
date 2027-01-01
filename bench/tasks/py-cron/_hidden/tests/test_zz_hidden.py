import random
import unittest
from datetime import datetime as D

from cron import next_fire
from tests._quartz_ref import next_fire as ref


def chain(expr, after, n):
    out = []
    for _ in range(n):
        after = next_fire(expr, after)
        out.append(after)
        if after is None:
            break
    return out


class Hidden(unittest.TestCase):
    def test_hidden_last_day_family(self):
        a = D(2024, 1, 1)
        self.assertEqual(chain("0 0 0 L * ?", a, 3), [D(2024, 1, 31), D(2024, 2, 29), D(2024, 3, 31)])
        self.assertEqual(chain("0 0 0 L-3 * ?", a, 2), [D(2024, 1, 28), D(2024, 2, 26)])
        self.assertEqual(chain("0 0 0 LW * ?", D(2024, 3, 1), 2), [D(2024, 3, 29), D(2024, 4, 30)])
        self.assertEqual(next_fire("0 0 0 LW * ?", D(2024, 8, 1)), D(2024, 8, 30))

    def test_hidden_nearest_weekday(self):
        self.assertEqual(next_fire("0 0 0 15W * ?", D(2024, 6, 1)), D(2024, 6, 14))
        self.assertEqual(next_fire("0 0 0 15W * ?", D(2024, 9, 1)), D(2024, 9, 16))
        self.assertEqual(next_fire("0 0 0 1W * ?", D(2024, 5, 20)), D(2024, 6, 3))
        self.assertEqual(next_fire("0 0 0 31W * ?", D(2024, 3, 1)), D(2024, 3, 29))

    def test_hidden_day_of_week_specials(self):
        a = D(2024, 1, 1)
        self.assertEqual(chain("0 0 12 ? * 6#3", a, 2), [D(2024, 1, 19, 12), D(2024, 2, 16, 12)])
        self.assertEqual(chain("0 0 12 ? * 6L", a, 2), [D(2024, 1, 26, 12), D(2024, 2, 23, 12)])
        self.assertEqual(next_fire("0 0 0 ? * 1", a), D(2024, 1, 7))
        self.assertEqual(next_fire("0 0 0 ? * L", a), D(2024, 1, 6))
        self.assertEqual(next_fire("0 0 9 ? * SUN", a), D(2024, 1, 7, 9))
        self.assertEqual(next_fire("0 0 0 ? * 2#5", a), D(2024, 1, 29))
        self.assertEqual(next_fire("0 0 0 ? * 2#5", D(2024, 2, 1)), D(2024, 4, 29))

    def test_hidden_fields_and_strictness(self):
        a = D(2024, 1, 1, 10, 0, 0)
        self.assertEqual(next_fire("0/15 * * * * ?", a), D(2024, 1, 1, 10, 0, 15))
        self.assertEqual(next_fire("0 30 9 ? * MON-FRI", D(2024, 1, 5, 9, 30)), D(2024, 1, 8, 9, 30))
        self.assertEqual(next_fire("0 30 9 ? * MON-FRI", D(2024, 1, 5, 9, 29, 59, 500000)), D(2024, 1, 5, 9, 30))
        self.assertEqual(next_fire("0 0 0 1 */3 ?", a), D(2024, 4, 1))
        self.assertEqual(next_fire("0 0 0 1 FEB,AUG ?", a), D(2024, 2, 1))
        self.assertEqual(next_fire("5 10-12/2 22 * * ?", a), D(2024, 1, 1, 22, 10, 5))

    def test_hidden_year_and_never(self):
        a = D(2024, 1, 1)
        self.assertEqual(next_fire("0 0 0 1 1 ? 2026", a), D(2026, 1, 1))
        self.assertIsNone(next_fire("0 0 0 1 1 ? 2023", a))
        self.assertIsNone(next_fire("0 0 0 30 2 ?", a))
        self.assertEqual(next_fire("0 0 0 29 2 ?", a), D(2024, 2, 29))
        self.assertEqual(next_fire("0 0 0 29 2 ?", D(2024, 3, 1)), D(2028, 2, 29))

    def test_hidden_rejects_invalid(self):
        bad = ["0 0 * * *", "0 0 0 * * ? 2025 1", "60 0 0 * * ?", "0 60 0 * * ?", "0 0 24 * * ?",
               "0 0 0 32 * ?", "0 0 0 0 * ?", "0 0 0 1 13 ?", "0 0 0 ? * 0", "0 0 0 ? * 8",
               "0 0 0 * * *", "0 0 0 ? * ?", "0 0 0 1 * MON", "0 0 0 ? * 6#6", "0 0 0 ? * FOO",
               "x 0 0 * * ?", ""]
        for e in bad:
            with self.subTest(expr=e):
                with self.assertRaises(ValueError):
                    next_fire(e, D(2024, 1, 1))

    def test_hidden_matches_quartz_randomized(self):
        rnd = random.Random(1017)
        S = ["0", "0/15", "*/20", "5,35", "10-12", "*"]
        M = ["0", "*/30", "15", "0-5", "*"]
        H = ["*", "9", "9-17", "0/6", "22", "12,18"]
        MON = ["*", "1", "FEB", "2,8", "JAN-MAR", "*/3", "6-12/2"]
        DOM = ["*", "1", "15", "31", "L", "L-3", "1/10", "10-20"]  # nW and LW: real Quartz keeps the time of day when moving to the W day (bug), so only hand cases from midnight
        DOW = ["*", "MON-FRI", "2", "6L", "6#3", "2#1", "1#5", "SUN", "1,7", "L", "7L", "TUE,THU"]
        Y = ["", " 2025", " 2025-2027", " 2030"]
        bad = []
        for _ in range(400):
            if rnd.random() < 0.5:
                dom, dow = rnd.choice(DOM), "?"
            else:
                dom, dow = "?", rnd.choice(DOW)
            e = " ".join([rnd.choice(S), rnd.choice(M), rnd.choice(H), dom, rnd.choice(MON), dow]) + rnd.choice(Y)
            a = D(2024, 1, 1) + (D(2029, 1, 1) - D(2024, 1, 1)) * rnd.random()
            a = a.replace(microsecond=0)
            want = ref(e, a)
            try:
                got = next_fire(e, a)
            except Exception as ex:  # noqa: BLE001
                got = repr(ex)
            if got != want:
                bad.append((e, a, got, want))
        self.assertEqual(bad[:5], [], "%d/400 mismatches" % len(bad))


if __name__ == "__main__":
    unittest.main()
