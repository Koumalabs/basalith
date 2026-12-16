---
title: AI agents
description: Install the Basalith skills in Claude Code, Codex, Cursor and other coding agents, and give any LLM the documentation as llms.txt.
sidebar:
  order: 20
---

Coding agents can install, connect, run and migrate to Basalith for you. Two things help them get it right: the **Basalith skills**, which hold the exact commands and the traps to avoid, and **llms.txt**, the documentation in plain text.

## Install the skills

The skills live in the [`skills` folder of the repository](https://github.com/Koumalabs/basalith/tree/main/skills) and install with [`npx skills`](https://www.npmjs.com/package/skills), which works with Claude Code, Codex, Cursor, GitHub Copilot, Gemini CLI, OpenCode and other agents. You need Node.js.

In your project folder, install all of them:

```sh
npx skills add Koumalabs/basalith
```

The command asks which skills and which agents to install them for. To skip the questions, or to choose:

```sh
npx skills add Koumalabs/basalith --list                     # see the skills, install nothing
npx skills add Koumalabs/basalith --skill basalith-migrate   # one skill
npx skills add Koumalabs/basalith --global                   # for every project of your user
npx skills add Koumalabs/basalith --agent claude-code --yes  # one agent, no questions
```

To get the latest version later, or to remove them:

```sh
npx skills update
npx skills remove basalith-connect
```

## The skills

| Skill | What the agent can then do |
|---|---|
| `basalith-install` | Check the requirements with you (ports at your hosting provider, domain or IP address), install, install next to Nginx or other services, script an unattended install, read a failed check |
| `basalith-connect` | Set up Vercel, Prisma 6 or 7, Drizzle, node-postgres or psql with `DATABASE_URL` and `DIRECT_URL`, pick the right `sslmode`, work around what transaction mode does not keep |
| `basalith-operate` | Read `doctor`, create databases, back up and restore, update, tune the pool, open a port, add a domain, alerts and cache; it asks you before anything that cuts connections or deletes data |
| `basalith-migrate` | Move a database from Supabase, Neon, RDS, Railway, Render, Heroku or any Postgres: check the extensions first, dump, restore through the session alias, check the copy, plan the switch |

Then ask in your own words, for example: "Migrate my Neon database to my Basalith server", or "Connect this Next.js app to Basalith with Drizzle".

:::caution[The agent runs commands on your server]
The skills tell the agent to ask before a command that cuts connections or deletes data. Read what it is about to run on the server anyway, as you would for a colleague. Connection URLs carry the database password: give them to the agent through environment variables or `.env`, never in a prompt you share.
:::

## llms.txt

For an LLM without the skills, or to paste into a chat, the documentation is also served as plain text:

| File | Contents |
|---|---|
| [`/llms.txt`](/llms.txt) | A summary of Basalith and the list of the documentation pages, with a line on each |
| [`/llms-full.txt`](/llms-full.txt) | The whole documentation in one Markdown file |

Both are built from these pages each time the site is deployed, so they never fall behind the documentation.
