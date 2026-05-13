ALTER TABLE suite_cases
  DROP KEY idx_suite_cases_version_binding,
  DROP COLUMN version_binding;
