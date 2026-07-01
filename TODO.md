# TODO

- [x] Stop checking HH on each WebUI load
- [x] Implement checkpoints and in-flight status reports for every job in the dashboard
- [x] Remove (GMT +3) from the scheduler section header
- [x] Telegram retrieval should report how many ads it actually retrieved, not the total number of ads in DB
- [x] AI section should have the API URL
- [x] Refine prompts for classification and digest creation
- [ ] Maybe remove or rethink Area IDs from Headhunter
- [x] Restructure the codebase. No jobstack/jobstack anymore. Clear separation of code and runtime data
- [ ] Implement the website monitoring tool
- [ ] Optimise the hh_activity feature. Why does it always run 11 ads? Why does it not retry if the rank is not 100%?
- [x] Rename Component Status to Status
- [x] Truncate or delete `/var/log/jobstack/jobstack.err` on server.local. The file is full of pre-refactor crash traces (from the `daemon.cli` / `webui.setup_routes` import failures) that no longer apply. 4 KB of noise.
- [x] Replace the `PYTHONPATH="${JOBSTACK_DIR}/src"` workaround in `/etc/conf.d/jobstack` and `/etc/init.d/jobstack` with a proper entry-point wrapper. The current setup is a deploy-config bit that lives outside the repo. Options: (a) a thin wrapper script that prepends `sys.path` before importing `main`, (b) switch to a `src` package layout (re-introduces `__init__.py`, defeats the refactor), (c) make `main` a real importable package. Defer until the workaround bites.
- [x] On server.local, install the production venv without `[dev]` so pytest/ruff/vulture don't ship to production. Current state: `pip install -e '.[dev]'` was run to register the new entry point, leaving dev deps in the prod venv.
