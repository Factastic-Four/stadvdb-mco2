# Notebooks

`results.ipynb` reads the newest `results/*.csv` (written by `go run ./cmd/testrunner`) and shows
a pass/fail table per case and the deadlock and lock-timeout counts per isolation level.

```bash
go run ./cmd/testrunner                              # writes results/<stamp>.{log,json,csv}
uv sync --project scripts --extra notebook           # one time: pandas, matplotlib, jupyter
uv run --project scripts --extra notebook jupyter lab notebooks/results.ipynb
```

Run all cells. The chart cell is optional: without matplotlib it prints a hint instead.
