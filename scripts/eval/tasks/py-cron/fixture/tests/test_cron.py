import unittest
from datetime import datetime

from cron import next_fire


class TestCron(unittest.TestCase):
    def test_every_minute(self):
        self.assertEqual(next_fire("0 * * * * ?", datetime(2024, 1, 1, 10, 0, 30)),
                         datetime(2024, 1, 1, 10, 1, 0))


if __name__ == "__main__":
    unittest.main()
