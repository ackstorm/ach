# See, search and describe Environments

An Environment is what a tool may use: models, MCP servers, A2A agents (runtime) and
plugins, skills, prompts, instructions, artifacts (context).

```bash
ach-cli environment list                       # the Environments your teams may use
ach-cli environment describe <environment>     # what one contains
ach-cli search <words...>                      # find anything across all of them
```

- `ach-cli search finops` matches the name and description of each Environment, MCP server, agent
  and MCP tool, and the name of every plugin, skill, prompt, instruction, artifact and model,
  case-insensitively; every word must match. It does not search what a skill or plugin says inside.
  `--kind skill,plugin` keeps only those kinds, and without words it lists them all.
  `ENVIRONMENT` names the first Environment that has it and how many more do; `-o json` lists all.
- `environment describe --metadata-only` skips the content lookup and is faster when you only
  need the description and runtime.
- `-o json` on `environment list`, `search` and `environment describe` gives output you can parse.
  `environment describe -o json` prints `{"environment","runtime","context"}`: the environment's
  `name`, `namespace`, `status`, `description`, `conditions` (`[]` when none) and `descriptions`
  (kind → item → what it is for, `{}` when none), then the
  runtime and context lists the table shows. `runtime` and `context` are `null` when the
  content lookup is unavailable or skipped with `--metadata-only`.

If the Environment the user needs is not listed, they do not have access to it. Signing
in again will not help: a platform administrator grants it by adding one of the user's
teams to that Environment. Administrators can see every Environment with
`environment list --admin` (others get `403 not_admin`).

A user can belong to several Environments: grants add up. A common shape is the
organization-wide baseline and the user's team Environment installed globally, plus one
Environment per tool (`tools-*`) installed in the project folders that use it.
