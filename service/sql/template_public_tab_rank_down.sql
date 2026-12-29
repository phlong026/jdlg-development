-- Optional read index only. No records or columns are removed.
ALTER TABLE templates DROP INDEX idx_public_tab_rank, ALGORITHM=INPLACE, LOCK=NONE;
