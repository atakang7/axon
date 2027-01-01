import unittest
from stats.basic import median


class Hidden(unittest.TestCase):
    def test_hidden_even(self):
        self.assertEqual(median([1, 2, 3, 4]), 2.5)

    def test_hidden_even_unsorted(self):
        self.assertEqual(median([10, 2, 4, 8]), 6)

    def test_hidden_odd(self):
        self.assertEqual(median([5, 1, 3]), 3)

    def test_hidden_single(self):
        self.assertEqual(median([7]), 7)

    def test_hidden_empty(self):
        with self.assertRaises(ValueError):
            median([])
