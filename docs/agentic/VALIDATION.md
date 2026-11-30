# Проверка bootstrap

Дата: 2026-11-30. Среда: macOS, Codex CLI 0.172.0. Продуктовых тестов нет,
поскольку приложение не создавалось.

| Проверка | Фактический результат |
| --- | --- |
| `codex --version`, `--help`, `features list` | CLI 0.172.0; встроенные multi-agent tools доступны |
| TOML: config и четыре роли | Python tomllib: PASS; defaults соответствуют заданию |
| Frontmatter трёх skills | Ruby YAML.safe_load: PASS |
| Штатный `quick_validate.py` | Не выполнил валидацию: ModuleNotFoundError для PyYAML |
| `app-server --strict-config` и `config/read` | PASS в отдельном временном CODEX_HOME с trusted project; слой проекта активен, effort xhigh, workspace-write, лимит 3 |
| `skills/list`, forceReload | Три project skills enabled, errors пуст |
| `codex debug prompt-input` | Все четыре роли и три skills включены в model-visible context; role efforts high/medium/high/xhigh |
| `codex debug models --bundled` | medium/high/xhigh присутствуют в поддерживаемых уровнях каталога; доступ аккаунта ко всем моделям этим не проверяется |
| Делегирование текущей сессии | Отдельный `bootstrap_developer` получил задачу и вернул результат; QA получил независимую задачу и вернул результаты |

Runtime-пробы использовали штатный JSON-RPC app-server после `initialize`:
`config/read` с cwd/includeLayers и `skills/list` с cwds/forceReload. Схемы получены
от установленного `codex app-server generate-json-schema --experimental`.
Временный probe — одноразовая проверка, не внешний оркестратор и не часть проекта.
CLI `-c projects.…trust_level` не активировал project layer в config/read;
только trusted entry в временном CODEX_HOME дала подтверждённую загрузку.

Повторяемая локальная проверка: `python3 scripts/validate-agentic.py`.
Она не заменяет полный Codex schema parser или YAML parser, проверяет описанный
в исходнике subset frontmatter и локальные Markdown-ссылки, не подтверждает
наличие моделей, применение sandbox или фактическое соблюдение процесса.
После доверия проекту можно повторить `codex --strict-config app-server
--print-startup-config` и `codex debug prompt-input`; последний вывод содержит
контекст пользователя, поэтому не публикуй его целиком в Git.

Не проверены нагрузочное достижение лимита потоков, worktree-интеграция,
поведение на других ОС/версиях и полный цикл продуктовой разработки. Именованное
делегирование через новые custom roles в текущей уже открытой сессии не проверено:
для применения этих ролей нужна новая сессия; текущий smoke подтверждает встроенный
механизм делегирования и получение ответа, а debug prompt — обнаружение ролей.
Обязательность ревью, лимит его итераций и запреты ролей не являются ACL/CI gates.

Финальный validator выполнен архитектором и QA на готовом дереве: exit 0.
QA также проверил 16 сценариев временных копий: baseline, смена model/effort и
14 повреждений; все ожидаемые результаты совпали (отчёт BOOT-QA).

Проверка ограничения доступа: `codex -c 'sandbox_mode="read-only"' sandbox python3
-c 'from pathlib import Path; Path(".agentic-readonly-probe").write_text("unexpected write")'`
из корня проекта с временным trusted CODEX_HOME вернула ожидаемый PermissionError
(exit 1); файл не появился. Это положительная проверка запрета записи, а не
успешное выполнение записи. Запуск sandbox потребовал разрешённой эскалации
внешней сессии, чтобы macOS могла создать вложенную песочницу.

Независимое ревью 1: отдельная read-only CLI-сессия, verdict APPROVED, существенных
замечаний нет. Обнаружен MINOR REV-001 в обработке некорректного YAML скриптом;
подробности и исправление фиксируются в DEVELOPMENT_LOG.md. Ревьюер подтвердил
совпадение всех файлов с переданным Git tree, проверил defaults, YAML и 15 случаев
validator в памяти (14 ожидаемых результатов, один выявленный дефект).

Повторное независимое ревью 2: APPROVED, Findings: нет, REV-001 закрыт.
Ревьюер воспроизвёл проблему на старой версии и проверил baseline + шесть
пограничных значений на новой; результаты совпали с Ruby YAML. Общий validator
и проверки неизменности снимка прошли. Непроверенные runtime-возможности выше
сохраняют свой статус; успешное ревью не превращает их в проверенные.
