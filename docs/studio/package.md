# ReadyRec Studio

A personal recommendation workbench with an embedded web interface. Import ratings, compare models, and export recommendations on your own machine.

## Quick start

In a Python 3.10+ virtual environment, install the wheel for your platform and launch Studio.

```sh
python -m pip install readyrec-studio
readyrec-studio
```

Or install it as an isolated tool with `uv tool install readyrec-studio`. The package provides two native commands, `readyrec-studio` and `readyrec-studio-backup`. Prebuilt wheels support macOS 12+ and glibc-based Linux on x86-64 and ARM64. Building from source also requires Go, Node.js 24 and npm.

Run the command from a trusted directory. Studio opens a private link in your browser and keeps your projects in `.readyrec-studio/` under that directory. Use `readyrec-studio -data /path/to/workspace` to select a fixed workspace. Press Ctrl+C to stop.

[Installation and Docker](https://github.com/zerolovesea/ReadyRec/blob/main/docs/studio/install.md) · [Movie recommendation tutorial](https://github.com/zerolovesea/ReadyRec/blob/main/docs/examples/README.en.md) · [Website](https://readyrec.work/)
