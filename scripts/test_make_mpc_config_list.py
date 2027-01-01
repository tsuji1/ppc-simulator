"""make_mpc_config_list.py のテスト。python3 -m unittest で実行する（banana に pytest を入れなくてよいように）。"""

import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import make_mpc_config_list as m  # noqa: E402

SCRIPT = Path(m.__file__)


class MakeConfigs(unittest.TestCase):
    def test_asymmetric(self):
        c = m.make_configs([24], list(range(8, 24)), [2**k for k in range(10, 16)], [2, 4, 8], 4096)
        self.assertEqual([t // 1024 for t in c], [5, 6, 9, 10, 12, 18, 20, 24, 36, 40, 48])  # 1K+2K は下限で外れる
        self.assertEqual(len(c[12288]), 32)  # 4K+8K と 8K+4K、p2 が 16 通り
        self.assertIn("24:8192,18:4096", c[12288])
        self.assertIn("24:4096,18:8192", c[12288])
        self.assertNotIn(8192, c)  # 等分は入らない

    def test_all_pairs(self):
        r = list(range(8, 25))
        c = m.make_configs(r, r, [2048, 8192, 32768], [1])
        self.assertEqual(list(c), [4096, 16384, 65536])
        for v in c.values():
            self.assertEqual(len(v), 136)  # 17 個から 2 個を選ぶ
            self.assertEqual(len(set(v)), 136)
        self.assertIn("24:2048,18:2048", c[4096])
        self.assertNotIn("18:2048,24:2048", c[4096])  # 1 層目が長いほう

    def test_not_power_of_two(self):
        with self.assertRaises(ValueError):
            m.make_configs([24], [18], [3072], [1])


class Cli(unittest.TestCase):
    def run_cli(self, tmp: Path, capacities: str) -> subprocess.CompletedProcess:
        (tmp / "t.tsv").write_text("# 見出し\nA B\t/x.pcap\t/x.rule\nC\t/y.pcap\t/y.rule\n")
        return subprocess.run(
            [sys.executable, SCRIPT, "--traces", tmp / "t.tsv", "--p1", "24", "--p2", "17-18", "--layers", "4096", "8192",
             "--ratios", "2", "--capacities", capacities, "--out", tmp / "o" / "list.tsv"],
            capture_output=True, text=True)

    def test_output(self):
        with tempfile.TemporaryDirectory() as d:
            r = self.run_cli(Path(d), "12288")
            self.assertEqual(r.returncode, 0, r.stderr)
            lines = (Path(d) / "o" / "list.tsv").read_text().splitlines()
            self.assertEqual(
                lines[0], "A B\t12288\t24:4096,17:8192;24:4096,18:8192;24:8192,17:4096;24:8192,18:4096")
            self.assertEqual([x.split("\t")[0] for x in lines], ["A B", "C"])

    def test_capacity_mismatch_stops(self):
        with tempfile.TemporaryDirectory() as d:
            self.assertNotEqual(self.run_cli(Path(d), "12288 24576").returncode, 0)
            self.assertFalse((Path(d) / "o" / "list.tsv").exists())


if __name__ == "__main__":
    unittest.main()
