# Запуск команды

Инфраструктура команды v0.1 проверена на Codex CLI **0.172.0**. Запуск самого
сервиса описан в [корневом README](../../README.md). Python 3.11+ нужен для локального валидатора;
для запуска команды нужен установленный и авторизованный Codex CLI и Git.

Из корня этого отдельного Git-репозитория:

```sh
codex --version
python3 scripts/validate-agentic.py
codex --strict-config
```

При первом запуске прими доверие к этому проекту в интерфейсе Codex, если согласен
загрузить его конфигурацию. Без доверия project config отключается, хотя skills
могут обнаруживаться. Проверка bootstrap использует временный CODEX_HOME и не
меняет пользовательское доверие. Если диалог не появляется, официальный механизм —
запись `[projects."/абсолютный/путь/к/репозиторию"]` с `trust_level = "trusted"`
в пользовательском `~/.codex/config.toml`; не переноси абсолютный путь в репозиторий.
После добавления/изменения конфигурации и ролей начни новую сессию Codex.
Текущая открытая сессия не доказывает применение новых файлов.

Передай техническое задание основному агенту, например:

```text
Ты Architect / Orchestrator. Прочитай AGENTS.md и docs/agentic/WORKFLOW.md.
Используй проектные роли backend, frontend, qa и reviewer, выбирая соответствующую
роль при делегировании. Выполни следующее ТЗ по этапам: <текст задания>.
```

Для безопасного smoke test в новой сессии:

```text
Делегируй роли qa отдельную задачу SMOKE-001: без изменения файлов прочитать
docs/agentic/PROTOCOL.md, вернуть его поля результата и маркер SMOKE_OK.
Разрешённые пути записи: нет; зависимости: нет. Дождись ответа и покажи его.
Не разрабатывай приложение и не создавай коммит.
```

Наблюдение за потоками: `/subagents`. Реальные названия и аргументы инструментов
делегирования берутся из текущей сессии; skills не создают собственный оркестратор.

## Настройка моделей и reasoning

| Роль | Файл | Значение |
| --- | --- | --- |
| Architect | `.codex/config.toml` | `model_reasoning_effort = "xhigh"` |
| Backend | `.codex/agents/backend.toml` | `high` |
| Frontend | `.codex/agents/frontend.toml` | `medium` |
| QA | `.codex/agents/qa.toml` | `high` |
| Reviewer | `.codex/agents/reviewer.toml` | `xhigh` |

`model` отсутствует: основной агент использует настройку пользователя/выбор CLI,
субагенты наследуют разрешённую модель родителя. Для независимого выбора добавь
`model` в соответствующий файл, используя ID из своего `/model` или
`codex debug models`. Доступность зависит от аккаунта и провайдера. Указанный в
файле роли effort имеет приоритет над наследованием и spawn-параметром.
Меняй `model_reasoning_effort` там же; сверяй поддержку новым выбранным model.
Встроенный каталог 0.172.0 подтверждает `medium`, `high`, `xhigh`, но не доступ
каждого аккаунта к любой модели. Название модели в инфраструктуре не закреплено.

## Ревью в отдельной read-only сессии

Для более строгой изоляции после остановки писателей и фиксации snapshot ID запусти
отдельный `codex exec`. Архитектор подготавливает постановку по PROTOCOL.md
в `.agentic-local/review-task.txt` с требованиями, критериями, снимком, номером
итерации и указанием прочитать reviewer role и agentic-review skill.

```sh
codex exec --sandbox read-only --ephemeral \
  -c 'approval_policy="never"' \
  -c 'agents.enabled=false' \
  -c 'model_reasoning_effort="xhigh"' \
  --output-last-message .agentic-local/review-result.txt \
  - < .agentic-local/review-task.txt
```

Это отдельный CLI-процесс; он не применяет файл custom reviewer автоматически.
Его назначение и инструкции передаются в review-task.txt. Если у reviewer изменены
model/effort, архитектор переносит их в CLI-аргументы (для model — `--model`).
Вывод сохраняет CLI, не агент. `approval_policy=never` не разрешает выход из sandbox.
Унаследованные MCP/приложения имеют отдельные разрешения: read-only файловой
песочницы не превращает внешние инструменты в read-only; ревьюеру запрещены любые
мутации и следует отключить не относящиеся к ревью подключения перед запуском.
При недоступности такого запуска используй встроенный reviewer с отдельным
контекстом и явно зафиксируй, что запрет записи обеспечивается инструкцией.

## Что обеспечивается технически

- После загрузки project config `agents.max_concurrent_threads_per_session = 3`
  ограничивает открытые дочерние потоки в сессии; основной не учитывается.
- Основной sandbox — `workspace-write`, подтверждения — `on-request`.
  Фактические ограничения могут быть усилены управляемой политикой.
- Отдельный запуск `--sandbox read-only` ограничивает файловые записи его tools.
  В custom role нельзя изменить sandbox/approval родителя.
- TOML разбирается CLI; skills обнаруживаются штатным механизмом.

Только инструкциями обеспечиваются Allowed paths внутри workspace, запрет QA
менять продукт, отсутствие записей встроенного reviewer, эксклюзивное управление
Git архитектором, максимум три ревью, независимость и обязательность приёмки,
отсутствие пересекающихся писателей и стабильность снимка. Git hooks/CI и внешний
оркестратор не добавлены. Validator проверяет структуру, не исполняет этот процесс.

Подробности фактической проверки и непроверенные возможности: [VALIDATION](VALIDATION.md).

## Источники

Проверены 2026-11-30: установленный CLI (`--help`, `features list`,
`app-server generate-json-schema`, `debug models`, `debug prompt-input`),
[субагенты и custom agents](https://learn.chatgpt.com/docs/agent-configuration/subagents),
[конфигурация](https://learn.chatgpt.com/docs/config-file/config-reference),
[skills](https://learn.chatgpt.com/docs/build-skills),
[доверие и порядок конфигурации](https://learn.chatgpt.com/docs/config-file/config-basic).
Legacy `[agents.<name>]`/`config_file` ещё описаны в справочнике, но здесь выбран
актуальный standalone формат `.codex/agents/*.toml`, обнаруженный бинарником.
Deprecated `features.multi_agent` не задаётся; применяется `agents.enabled`.
