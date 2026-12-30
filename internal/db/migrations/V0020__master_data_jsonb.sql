CREATE TABLE master_data_catalog(
    id integer PRIMARY KEY CHECK(id = 1),
    version text NOT NULL,
    publish_timestamp bigint NOT NULL,
    uri text NOT NULL,
    generation bigint NOT NULL CHECK(generation > 0),
    updated_at bigint NOT NULL
);

CREATE TABLE master_data_documents(
    entity_type text NOT NULL,
    row_id bigint NOT NULL CHECK(row_id > 0),
    source_index bigint NOT NULL CHECK(source_index >= 0),
    parent_row_id bigint,
    master_id bigint,
    payload jsonb NOT NULL,
    PRIMARY KEY(entity_type, row_id)
);

CREATE INDEX ix_master_data_documents_master
    ON master_data_documents(entity_type, master_id);
CREATE INDEX ix_master_data_documents_parent
    ON master_data_documents(entity_type, parent_row_id);
CREATE INDEX ix_master_data_documents_source
    ON master_data_documents(entity_type, source_index);
CREATE INDEX ix_master_data_documents_payload
    ON master_data_documents USING gin(payload jsonb_path_ops);

CREATE TABLE master_data_sources(
    source_file text PRIMARY KEY,
    row_count bigint NOT NULL CHECK(row_count >= 0),
    status text NOT NULL,
    imported_at bigint NOT NULL
);
