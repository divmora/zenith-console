-- USD per million tokens; NULL = charged at the input price.
ALTER TABLE model_profiles
    ADD COLUMN cached_input_price DOUBLE PRECISION, -- input tokens read from a prompt cache
    ADD COLUMN cache_write_price  DOUBLE PRECISION; -- input tokens written to a prompt cache
