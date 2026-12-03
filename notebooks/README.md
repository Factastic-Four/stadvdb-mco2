# Notebooks

`results.ipynb` reads `all-runs.csv` from `results/final/cloud` and `results/final/laptop`, not
the newest `results/*.csv`. It shows a pass/fail table per case and the deadlock and lock-timeout
counts per isolation level.

```bash
uv sync --project scripts --extra notebook           # one time: pandas, matplotlib, jupyter
uv run --project scripts --extra notebook jupyter lab notebooks/results.ipynb
```

Run all cells. The chart cell is optional: without matplotlib it prints a hint instead.
