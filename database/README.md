# PostgreSQL

PostgreSQL 19 хранит каталог, пользователей, настройки, логическую ёмкость, журнал и кандидатов очистки. Из корня задайте `POSTGRES_DB`, `POSTGRES_USER`, `POSTGRES_PASSWORD`, `DB_HOST` и `DB_PORT` в `.env` и выполните `docker compose up --build`. Данные хранятся в томе `postgres-data`, смонтированном в `/var/lib/postgresql`.

Backend применяет `migrations/` и `seeds/` в порядке имён под блокировкой инициализации. Начальные данные содержат два диска, десять системных настроек и первого администратора из окружения. Пользовательские файлы и папки добавляются через API.

## ER-диаграмма

```mermaid
erDiagram
    USERS ||--o{ FOLDERS : владеет
    USERS ||--o{ FILES : владеет
    FOLDERS o|--o{ FOLDERS : родитель
    FOLDERS o|--o{ FILES : содержит
    STORAGES ||--o{ FILES : размещает
    USERS o|--o{ ACTION_LOG : исполняет
    FILES o|--o{ ACTION_LOG : относится
    STORAGES ||--o{ ORPHAN_OBJECTS : содержит
    USERS {
        uuid user_id PK
        varchar login UK
        varchar password_hash
        varchar display_name "NULL допустим"
        timestamptz registered_at
        varchar role
    }
    FOLDERS {
        uuid folder_id PK
        uuid owner_id FK
        uuid parent_id FK "NULL — корень"
        varchar name
        timestamptz created_at
        boolean is_deleted
        timestamptz deleted_at "NULL допустим"
    }
    FILES {
        uuid file_id PK
        uuid creator_id FK
        uuid folder_id FK "NULL — корень"
        uuid object_id "ключ внешнего объекта"
        varchar name
        bigint size_bytes
        varchar file_type "NULL допустим"
        varchar hash
        varchar priority
        uuid storage_id FK
        timestamptz created_at
        timestamptz last_used_at "NULL допустим"
        boolean is_deleted
        timestamptz deleted_at "NULL допустим"
    }
    STORAGES {
        uuid storage_id PK
        varchar name UK
        varchar type
        bigint capacity_bytes
        integer fill_threshold_percent
        boolean is_enabled
    }
    SETTINGS {
        varchar key PK
        varchar value
        varchar description "NULL допустим"
    }
    ACTION_LOG {
        uuid action_id PK
        varchar actor_type
        uuid user_id FK "NULL для системы"
        uuid file_id FK "NULL допустим, ON DELETE SET NULL"
        varchar event_type
        jsonb details "NULL допустим"
        timestamptz occurred_at
    }
    ORPHAN_OBJECTS {
        uuid storage_id PK, FK
        uuid object_id PK
        timestamptz first_detected_at
    }
```

MinIO находится вне PostgreSQL. `storages.type` определяет клиент и бакет, `object_id` служит ключом в выбранном бакете. Несколько `files` могут указывать на один внешний объект. В `orphan_objects` ключ пары идентифицирует кандидат на удаление такой внешней копии.

Активные имена папок и файлов проверяют частичные уникальные индексы по владельцу, родителю и имени. `NULLS NOT DISTINCT` применяет ограничение и в корне. При удалении файла ссылка `action_log.file_id` обнуляется, снимок имени остаётся в `details`.

На изолированном стенде проверьте, что `docker compose exec postgres sh -c 'psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -c "\dt"'` показывает семь таблиц. Повторите запуск с тем же томом и проверьте сохранение данных по [T1](../docs/TESTING.md#t1-стенд-и-запуск).
