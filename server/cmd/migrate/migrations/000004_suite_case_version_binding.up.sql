ALTER TABLE suite_cases
  ADD COLUMN version_binding VARCHAR(32) NOT NULL DEFAULT 'follow_latest' AFTER test_case_version_id,
  ADD KEY idx_suite_cases_version_binding (version_binding);

UPDATE suite_cases sc
JOIN test_cases tc ON tc.id = sc.test_case_id
SET sc.version_binding = 'follow_latest',
    sc.test_case_version_id = tc.current_version_id
WHERE tc.current_version_id IS NOT NULL
  AND (sc.version_binding = 'follow_latest' OR sc.version_binding = '' OR sc.version_binding IS NULL);
