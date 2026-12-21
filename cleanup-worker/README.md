# Фоновая очистка

Compose запускает `cleanup-worker` после готовности backend. Процесс читает настройки из PostgreSQL и запускает первый проход сразу. На каждом старте обработка известных кандидатов начинается не раньше чем через минуту. Срок корзины, выдержка объектов, срок журнала и пауза между проходами задаются в настройках.

Из корня заполните `.env` по [шаблону](../.env.example) и выполните `docker compose up --build`. Worker использует параметры PostgreSQL и обоих MinIO из того же окружения. Время работы определяют `trash_retention_days`, `orphan_object_grace_hours`, `cleanup_interval_days` и `action_log_retention_days` из БД. У процесса нет HTTP-порта.

Проверьте `docker compose ps cleanup-worker`, события очистки в «Журнале действий» и `go test ./cleanup-worker/...` из корня. Проверки с реальными PostgreSQL и двумя MinIO описаны в [T5](../docs/TESTING.md#t5-корзина-и-физическое-удаление).
