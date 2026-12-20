SELECT current_database() AS database,
       current_user AS "user",
       version() AS version,
       current_setting('server_version_num') AS server_version_num,
       COALESCE(
         (SELECT string_agg(datname, E'\n' ORDER BY datname)
          FROM pg_database
          WHERE NOT datistemplate),
         ''
       ) AS databases
