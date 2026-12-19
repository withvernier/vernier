SELECT to_regclass('ctx_next.goose_db_version') IS NOT NULL,
       to_regclass('ctx_next.reply') IS NOT NULL,
       to_regclass('ctx_next.desk_extra_migrations') IS NOT NULL;
