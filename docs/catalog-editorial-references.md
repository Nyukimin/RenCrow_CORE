# Catalog editorial references

The optional hobby-graph table stores separately labeled editorial notes and links
for existing novels (exact edition ID) and music works (exact catalog item ID).
This is not a new collector or a replacement for WorkSummary. The provider text,
summary counts, existing relationships, and refresh queue are unchanged.

The local CORE operator may import a rights-reviewed, bounded batch. Target paths
come from the regular validated CORE configuration. No remote write API is added.

    rencrow person-related editorial-import --apply < reviewed.json
    rencrow person-related editorial-list novel ndl_bibliography:24291715

Envelope: schema rencrow.editorial-references.v1 and records (1 to 20). Fields:
category, item_id, kind, title, url, observed_at, and optional editorial_note_ja.
Kinds: editorial_note, official, interview, lyrics, chords, liner_notes. Only
editorial_note accepts an independently written Japanese note. For all other
kinds, supply only the link and label. Do not copy lyrics, articles or publisher
text into this store. Do not feed search-grounding redirect links into it.
A URL is evidence or a link for a person; this feature does not fetch it.

The existing related-catalog response includes editorial_references only when
present on the validated relationship. The Viewer labels these separately from
the source summary. Without the optional table, existing behavior is unchanged.
An import is transactional. Exact replay does not add rows. On a lost import
receipt, reconcile each key with editorial-list before retrying.
