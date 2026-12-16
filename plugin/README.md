# Prismic Zenith

Prismic Zenith lets Claude answer questions about your own Mac or Windows PC: why it is slow, which apps used the most CPU, memory or network, what is filling your disk and what is safe to clean up, and which errors showed up in the system logs. Claude reads your machine's current state and system logs live through `zenith-server`, queries the history it records (with SQL) when you ask about the past, and explains what it finds from the actual numbers.

The plugin contains one skill, `zenith`. Ask in plain words ("why is my Mac slow?", "what's taking up space?") or run it directly:

```text
/prismic-zenith:zenith now
/prismic-zenith:zenith Which processes had the highest CPU this afternoon?
```

## Requirements

- **Claude Code** (terminal, IDE extension, or the Code tab of Claude Desktop) running on the same computer as `zenith-server`. The skill calls `http://localhost:8080`, so it does not work in claude.ai chat or other cloud sessions, which cannot reach your computer.
- **zenith-server** installed and running. It is a separate program, not part of this plugin. Build and setup steps are in the [main repository README](https://github.com/tmintner/prismic-zenith#installation--setup). The server needs no LLM provider or API key for this plugin.
- **bash** and **curl**. These come with macOS; on Windows, Claude Code uses Git Bash.

## What the plugin runs and sends

The skill runs one script, `skills/zenith/scripts/zenith.sh`, which makes read-only HTTP requests to zenith-server's `/data` endpoints (health, schema, live system and process data, live log searches, read-only SQL over the recorded history, and the latest disk scan report).

- By default every request goes to `http://localhost:8080` on your own computer.
- If you set the `ZENITH_SERVER` environment variable, requests go to that address instead, such as another machine of yours reached through an SSH tunnel. Nothing else changes the destination.
- The plugin sends nothing to any other server, stores nothing, and never deletes or changes files. Disk cleanup suggestions are recommendations only.

## Privacy

zenith-server records process names, resource usage and folder and file paths in a local SQLite database on your computer, and reads system log messages from the OS when asked (it doesn't store them). This plugin only reads that data through the local server. What Claude reads becomes part of your Claude conversation, the same as anything else you share with Claude. The plugin itself collects no data, uses no third-party services, and keeps nothing between sessions. Questions: open an issue at https://github.com/tmintner/prismic-zenith/issues.

## License

MIT. See [LICENSE](LICENSE).
