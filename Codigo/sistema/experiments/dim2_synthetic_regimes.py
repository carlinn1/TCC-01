"""Dimensão 2 (Pacote E08) — Avaliação em 6 Regimes Sintéticos (RQ4 / H1a / H1b).

Executa comparação reprodutível entre previsão determinística (CPM) e estocástica
(Monte Carlo PERT-Beta) nos 6 regimes da monografia, incluindo R9 (correlação)
e R10 (viés sistemático +40%), reportando MAE, RMSE, Pinball Loss L_0.85 e cobertura P85.
"""

from __future__ import annotations

import math
import random
from dataclasses import dataclass

QUANTILE_TARGET = 0.85
PERT_LAMBDA = 4.0
DEFAULT_MC_DRAWS = 200


@dataclass(frozen=True)
class RegimeSpec:
    """Especificação paramétrica de um regime sintético da Dimensão 2."""

    code: str
    parallel_branches: int
    correlation_rho: float
    bias_multiplier: float


SIX_REGIMES: tuple[RegimeSpec, ...] = (
    RegimeSpec("R1_NOMINAL_K2", parallel_branches=2, correlation_rho=0.0, bias_multiplier=1.0),
    RegimeSpec("R2_NOMINAL_K4", parallel_branches=4, correlation_rho=0.0, bias_multiplier=1.0),
    RegimeSpec("R3_HIGH_VAR_K2", parallel_branches=2, correlation_rho=0.25, bias_multiplier=1.0),
    RegimeSpec("R4_HIGH_VAR_K4", parallel_branches=4, correlation_rho=0.25, bias_multiplier=1.0),
    RegimeSpec("R9_CORRELATED", parallel_branches=4, correlation_rho=0.50, bias_multiplier=1.0),
    RegimeSpec("R10_STRESS_BIAS", parallel_branches=4, correlation_rho=0.50, bias_multiplier=1.40),
)


def pinball_loss(y_true: float, y_pred: float, tau: float = QUANTILE_TARGET) -> float:
    """Calcula a Pinball Loss assimétrica L_tau para avaliação de quantil (H1b)."""
    diff = y_true - y_pred
    return tau * diff if diff >= 0.0 else (tau - 1.0) * diff


def _sample_pert(rng: random.Random, t_o: float, t_m: float, t_p: float) -> float:
    if t_p <= t_o:
        return t_o
    alpha = 1.0 + PERT_LAMBDA * (t_m - t_o) / (t_p - t_o)
    beta = 1.0 + PERT_LAMBDA * (t_p - t_m) / (t_p - t_o)
    return t_o + (t_p - t_o) * rng.betavariate(alpha, beta)


def _simulate_single_graph(rng: random.Random, regime: RegimeSpec, draws: int) -> dict[str, float]:
    branches = [(3.0, 5.0, 10.0) for _ in range(regime.parallel_branches)]
    cpm_est = max((o + PERT_LAMBDA * m + p) / (PERT_LAMBDA + 2.0) for o, m, p in branches)

    mc_samples = sorted(
        max(_sample_pert(rng, o, m, p) for o, m, p in branches) for _ in range(draws)
    )
    p50 = mc_samples[int(0.50 * (draws - 1))]
    p85 = mc_samples[int(QUANTILE_TARGET * (draws - 1))]
    mean_f = sum(mc_samples) / draws

    shock = 1.0 + regime.correlation_rho * (rng.random() - 0.5) * 0.4
    y_true = max(_sample_pert(rng, o, m, p) for o, m, p in branches) * shock * regime.bias_multiplier
    return {"y_true": y_true, "cpm": cpm_est, "mean_f": mean_f, "p50": p50, "p85": p85}


def evaluate_regime(regime: RegimeSpec, num_graphs: int, seed: int = 42) -> dict[str, float | str]:
    """Avalia um regime sintético em M grafos independentes e retorna métricas agregadas."""
    rng = random.Random(seed)
    rows = [_simulate_single_graph(rng, regime, DEFAULT_MC_DRAWS) for _ in range(num_graphs)]
    mae_p50 = sum(abs(r["y_true"] - r["p50"]) for r in rows) / num_graphs
    mae_cpm = sum(abs(r["y_true"] - r["cpm"]) for r in rows) / num_graphs
    rmse_mean = math.sqrt(sum((r["y_true"] - r["mean_f"]) ** 2 for r in rows) / num_graphs)
    pinball_85 = sum(pinball_loss(r["y_true"], r["p85"]) for r in rows) / num_graphs
    coverage_85 = sum(1 for r in rows if r["y_true"] <= r["p85"]) / num_graphs
    return {
        "regime": regime.code,
        "graphs": num_graphs,
        "mae_p50": round(mae_p50, 4),
        "mae_cpm": round(mae_cpm, 4),
        "rmse_mean": round(rmse_mean, 4),
        "pinball_l85": round(pinball_85, 4),
        "coverage_p85": round(coverage_85, 4),
    }


def run_all_regimes(num_graphs: int = 50, base_seed: int = 42) -> list[dict[str, float | str]]:
    """Executa todos os 6 regimes da Dimensão 2 com sementes determinísticas isoladas."""
    return [evaluate_regime(reg, num_graphs, base_seed + idx * 101) for idx, reg in enumerate(SIX_REGIMES)]
