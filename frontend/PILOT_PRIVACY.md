# Pilot privacy gate

The default forecast pages show aggregate risk and the viewer's own available recent forecast revisions and individual score. Program risk does not display personal rationale excerpts. This is presentation-layer minimization, **not** enforcement of authorization.

Before pilot launch, define which roles may see any individual's rationale and score, restrict those fields at the API boundary, apply retention rules and agree a cohort minimum for aggregate disclosure. Do not expose a hidden individual view simply through a browser toggle. Do not use individual scores in performance reviews. The backend API currently supplies records to authenticated clients; this PR alone does not establish privacy or access controls.