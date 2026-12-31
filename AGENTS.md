# AirToss 版本约定

- 每次交付一批改动，将版本 `X.Y` 的 `Y` 加 1，包括仅改图标或文案的情况。同一批改动的调试、修正和重复构建只计一次。
- 只有用户明确要求升级主版本时才改 `X`。例如 `1.9` 的下一版是 `1.10`。
- 桌面、网页和 EXE 文件名统一使用 `X.Y`。每次构建始终输出并交付 `build/bin/AirToss-X.Y.exe`，不生成无版本号的副本。
- 同步更新 `frontend/package.json` 和 `frontend/package-lock.json` 的项目版本为 `X.Y.0`、`backend/resources/airtoss.manifest` 的应用版本为 `X.Y.0.0`，以及 README 和项目现状中的版本号。
