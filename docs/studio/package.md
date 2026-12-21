# ReadyRec

ReadyRec lets you import data, compare recommendation models and serve or export results. The `readyrec` command starts the workbench and its backend together on your machine.

## Quick start

Use a Python 3.10+ virtual environment on macOS 12+ or Linux with glibc 2.17+. Prebuilt wheels support ARM64 and x86-64.

```sh
pip install readyrec
readyrec
```

With uv, run `uv tool install readyrec` and then `readyrec`, or try it once with `uvx readyrec`. Building from source requires Go, Node.js 24 and npm.

Run ReadyRec from a trusted directory. It opens a private link in your browser and saves projects in `.readyrec-studio/` under that directory. Use `readyrec -data /path/to/workspace` to select a fixed location. Press Ctrl+C to stop.

## One command for the workbench and services

| Command | Purpose |
| --- | --- |
| `readyrec` or `readyrec studio` | Start the personal workbench and its v3 API |
| `readyrec backup` and `readyrec restore` | Save offline history or restore a read-only copy |
| `readyrec serve` | Run the v1 or v2 service with its own workspace and administrator token |
| `readyrec server-backup` and `readyrec refresh` | Manage offline service backups and scheduled v2 batches |
| `readyrec spark`, `readyrec spark-refresh` and `readyrec handoff` | Manage Spark jobs, batch refreshes and delivery on a configured cluster |
| `readyrec version` and `readyrec --help` | Show the installed version or list commands |

[Installation and Docker](https://github.com/zerolovesea/ReadyRec/blob/main/docs/studio/install.md) · [Movie recommendation tutorial](https://github.com/zerolovesea/ReadyRec/blob/main/docs/examples/README.en.md) · [Website](https://readyrec.work/)
