"""summarize_nyc_minutes.py のテスト。"""
import unittest

from summarize_nyc_minutes import summarize


def row(cid, size, hits, index=0):
    return {"config_id": cid, "window_size": str(size), "window_index": str(index), "hits": str(hits), "packets": str(size)}


class SummarizeTest(unittest.TestCase):
    def rows(self):
        m, t = 1_000_000, 10_000_000
        return [
            row("mp-24-18-2048-2048", m, 1), row("mp-24-18-2048-2048", t, 8_000_000),
            row("mp-24-18-2048-2048-direct", m, 1), row("mp-24-18-2048-2048-direct", t, 1),
            row("ps-ideal-entry-cap4096", m, m), row("ps-ideal-entry-cap4096", t, t),
            row("ps-index112-cap4096", m, 900_000), row("ps-index112-cap4096", t, 9_000_000),
            row("ps-index118-cap4096", m, 800_000), row("ps-index118-cap4096", t, 9_500_000),
            row("ps-index118-cap4096", m, 999_999, index=1),
        ]

    def test_l_is_chosen_by_first_window(self):
        s = summarize(self.rows())
        self.assertEqual(s["vpc_l"], 12)  # 全体では L=18 が上だが、先頭 1M で選ぶ
        self.assertAlmostEqual(s["vpc"], 0.9)

    def test_crc_index_ids(self):
        rows = [{**r, "config_id": r["config_id"].replace("ps-index1", "ps-index400")} for r in self.rows()]
        self.assertEqual(summarize(rows)["vpc_l"], 12)

    def test_mpc_uses_crc(self):
        self.assertAlmostEqual(summarize(self.rows())["mpc"], 0.8)

    def test_missing_mpc_fails(self):
        with self.assertRaises(ValueError):
            summarize([r for r in self.rows() if r["config_id"] != "mp-24-18-2048-2048"])


if __name__ == "__main__":
    unittest.main()
