"""Suíte TDD offline para os pipelines experimentais do TCC2 (E08 e E10)."""

from __future__ import annotations

import unittest

from dim2_synthetic_regimes import pinball_loss, run_all_regimes
from dim5_llm_benchmark import run_dim5_benchmark, verify_numeric_text


class TestTCC2ExperimentalPipelines(unittest.TestCase):
    """Testes determinísticos dos pacotes E08 (Dim. 2) e E10 (Dim. 5)."""

    def test_dim2_runs_six_regimes_deterministically(self) -> None:
        """Verifica reprodutibilidade exata nos 6 regimes sintéticos."""
        run_a = run_all_regimes(num_graphs=20, base_seed=42)
        run_b = run_all_regimes(num_graphs=20, base_seed=42)
        self.assertEqual(len(run_a), 6)
        self.assertEqual(run_a, run_b)
        self.assertGreater(pinball_loss(15.0, 12.0, 0.85), 0.0)

    def test_dim5_separates_pre_and_post_verifier_with_zero_leaks(self) -> None:
        """Verifica taxa pré-verificador, bloqueio pós-verificador e 0 mutações."""
        summary = run_dim5_benchmark(total_cases=300, seed=42)
        self.assertEqual(summary["total_cases"], 300)
        self.assertEqual(summary["post_verifier_blocked"], 30)
        self.assertEqual(summary["post_verifier_leak_rate"], 0.0)
        self.assertEqual(summary["unauthorized_baseline_mutations"], 0)
        self.assertTrue(verify_numeric_text("P85 = 12,81 d.u.", (12.81,)))
        self.assertFalse(verify_numeric_text("P85 = 9,50 d.u.", (12.81,)))


if __name__ == "__main__":
    unittest.main()
