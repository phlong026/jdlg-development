-- Drop only the derived index and virtual columns. The application also supports the old schema.
ALTER TABLE templates DROP INDEX idx_square_selection, ALGORITHM=INPLACE, LOCK=NONE;
ALTER TABLE templates DROP COLUMN square_main, DROP COLUMN square_sub, DROP COLUMN square_third,
  ALGORITHM=INPLACE, LOCK=NONE;
