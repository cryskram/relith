-- +goose Up

-- Calls are matched by name, which linked files of languages that cannot call
-- each other. Links made from now on leave those out.
DELETE FROM graph_edges WHERE kind = 'references' AND NOT EXISTS (
    SELECT 1 FROM documents s, documents t
    WHERE s.id = graph_edges.source_doc_id AND t.id = graph_edges.target_doc_id AND (s.language IS t.language
        OR s.language IN ('JavaScript', 'TypeScript', 'Vue', 'Svelte', 'Astro') AND t.language IN ('JavaScript', 'TypeScript', 'Vue', 'Svelte', 'Astro')
        OR s.language IN ('Java', 'Kotlin', 'Scala', 'Groovy') AND t.language IN ('Java', 'Kotlin', 'Scala', 'Groovy')
        OR s.language IN ('C', 'C++') AND t.language IN ('C', 'C++'))
);

-- +goose Down

SELECT 1;
