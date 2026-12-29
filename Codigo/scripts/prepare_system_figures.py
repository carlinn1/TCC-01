#!/usr/bin/env python3
"""
Prepara e valida as figuras reais do sistema integrado Tática em PNG RGB opaco (200 DPI)
diretamente em Docs/monografia/figuras/:
  - fig09_dashboard_tatica.png
  - fig10_governanca_equipe_tatica.png

Suporta:
  1. Geração a partir de capturas brutas via --dashboard-src e --governance-src (recortando
     molduras superiores do navegador e barra de tarefas do SO, convertendo para RGB 8-bit opaco
     sobre fundo branco em 200 DPI, largura máxima 1400 px);
  2. Modo Cold Start idempotente (sem argumentos em clone limpo): valida e normaliza in-place
     os PNGs já versionados em Docs/monografia/figuras/ garantindo RGB opaco e 200 DPI.
"""
from __future__ import annotations

import argparse
import sys
from pathlib import Path
from PIL import Image, ImageOps, PngImagePlugin

ROOT_DIR = Path(__file__).resolve().parents[2]
FIG_DIR = ROOT_DIR / "Docs" / "monografia" / "figuras"
FIGURE_DPI = 200
MAX_WIDTH = 1400

TARGETS = {
    "dashboard": FIG_DIR / "fig09_dashboard_tatica.png",
    "governance": FIG_DIR / "fig10_governanca_equipe_tatica.png",
}


def to_opaque_rgb(img: Image.Image) -> Image.Image:
    if img.mode in ("RGBA", "LA") or (img.mode == "P" and "transparency" in img.info):
        rgba = img.convert("RGBA")
        bg = Image.new("RGB", rgba.size, (255, 255, 255))
        bg.paste(rgba, mask=rgba.split()[3])
        return bg
    return img.convert("RGB")


def crop_browser_and_taskbar(img: Image.Image) -> Image.Image:
    """Remove barra de abas/URL superior (~7.8%) e barra de tarefas inferior (~4.5%) em capturas 16:9."""
    w, h = img.size
    top = round(h * 0.078)
    bottom = round(h * 0.955)
    cropped = img.crop((0, top, w, bottom))
    return ImageOps.expand(cropped, border=1, fill=(220, 226, 232))


def save_normalized_png(img: Image.Image, dest: Path, crop_frame: bool) -> None:
    FIG_DIR.mkdir(parents=True, exist_ok=True)
    rgb = to_opaque_rgb(img)
    if crop_frame:
        rgb = crop_browser_and_taskbar(rgb)
    if rgb.width > MAX_WIDTH:
        new_h = round(rgb.height * (MAX_WIDTH / rgb.width))
        rgb = rgb.resize((MAX_WIDTH, new_h), Image.Resampling.LANCZOS)
    rgb.save(
        dest,
        format="PNG",
        optimize=True,
        pnginfo=PngImagePlugin.PngInfo(),
        dpi=(FIGURE_DPI, FIGURE_DPI),
    )


def verify_png(path: Path) -> None:
    if not path.exists() or path.stat().st_size < 1024:
        raise RuntimeError(f"Figura ausente ou menor que 1024 bytes: {path}")
    with Image.open(path) as im:
        if im.mode != "RGB":
            raise RuntimeError(f"Figura {path.name} deve ser RGB opaco, encontrado: {im.mode}")
        dpi = im.info.get("dpi", (0, 0))
        if round(dpi[0]) != FIGURE_DPI or round(dpi[1]) != FIGURE_DPI:
            raise RuntimeError(f"Figura {path.name} deve ter {FIGURE_DPI} DPI, encontrado: {dpi}")


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--dashboard-src", type=Path, default=None, help="Captura fonte para fig09_dashboard_tatica.png")
    parser.add_argument("--governance-src", type=Path, default=None, help="Captura fonte para fig10_governanca_equipe_tatica.png")
    args = parser.parse_args()

    sources = {
        "dashboard": args.dashboard_src,
        "governance": args.governance_src,
    }

    for key, dest in TARGETS.items():
        src = sources[key]
        if src is not None:
            if not src.exists():
                print(f"[ERRO] Arquivo de origem nao encontrado: {src}", file=sys.stderr)
                return 1
            with Image.open(src) as raw:
                save_normalized_png(raw, dest, crop_frame=True)
        else:
            if not dest.exists():
                print(
                    f"[ERRO] {dest} ainda nao existe; informe --{key}-src na geracao inicial.",
                    file=sys.stderr,
                )
                return 1
            with Image.open(dest) as existing:
                loaded = existing.copy()
            save_normalized_png(loaded, dest, crop_frame=False)

        verify_png(dest)

    print(
        "[OK] prepare_system_figures.py: fig09_dashboard_tatica.png e "
        "fig10_governanca_equipe_tatica.png verificadas (PNG RGB opaco, 200 DPI)."
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
