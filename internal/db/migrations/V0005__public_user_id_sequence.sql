CREATE SEQUENCE public_user_id_sequence AS bigint
    START WITH 100000000
    INCREMENT BY 1
    MINVALUE 100000000
    NO MAXVALUE
    CACHE 32;

SELECT setval(
    'public_user_id_sequence',
    GREATEST(
        COALESCE((SELECT MAX(public_user_id) + 1 FROM auth_accounts), 100000000),
        100000000),
    false);

ALTER TABLE auth_accounts
    ALTER COLUMN public_user_id
    SET DEFAULT nextval('public_user_id_sequence');

ALTER SEQUENCE public_user_id_sequence OWNED BY auth_accounts.public_user_id;
