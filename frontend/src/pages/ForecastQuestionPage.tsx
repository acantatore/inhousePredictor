import { useEffect, useMemo, useState } from 'react';
import { useParams } from 'react-router-dom';
import { api, ApiError } from '../lib/api';
import { useAuth } from '../context/AuthContext';
import type { ExternalSignalSnapshot, ForecastQuestion, ForecastQuestionOutcome, Market, Position } from '../types';
import { Card, EmptyState, ErrorState, Field, InlineNotice, LoadingState, SectionHeader, StatusPill, TextArea } from '../components/ui';
import { forecastProbabilityLabel, formatBpsPercent, formatDate, initialForecastProbability, isForecastClosed, ownForecastRecords, validEvidenceUrl } from '../lib/utils';
import { TradeTicket } from '../components/TradeTicket';

export function ForecastQuestionPage() {
  const { id = '' } = useParams();
  const { token, user, refreshUser } = useAuth();
  const [question, setQuestion] = useState<ForecastQuestion | null>(null);
  const [linkedMarket, setLinkedMarket] = useState<Market | null>(null);
  const [positions, setPositions] = useState<Position[]>([]);
  const [isLoading, setIsLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [probability, setProbability] = useState(5000);
  const [evidenceUrl, setEvidenceUrl] = useState('');
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState<string | null>(null);
  const [rationale, setRationale] = useState('');
  const [signal, setSignal] = useState<Pick<ExternalSignalSnapshot, 'source' | 'probability_bps' | 'note'>>({ source: 'Polymarket', probability_bps: 5400, note: '' });

  const isContributor = useMemo(() => question?.contributors?.some((candidate) => candidate.user_id === user?.id) ?? false, [question, user?.id]);
  const isResolver = question?.resolver_id === user?.id;

  useEffect(() => {
    if (!token) return;
    let active = true;
    setIsLoading(true);
    setError(null);
    setMessage(null);
    setEvidenceUrl('');
    setRationale('');
    setLinkedMarket(null);
    setPositions([]);
    api.getForecastQuestion(token, id)
      .then((item) => {
        if (!active) return;
        setQuestion(item);
        setProbability(initialForecastProbability(item, user?.id));
        if (item.linked_market_id) {
          void api.getMarket(token, item.linked_market_id).then((market) => { if (active) setLinkedMarket(market); }).catch(() => { if (active) setLinkedMarket(null); });
          void api.getPositions(token).then((next) => { if (active) setPositions(next || []); }).catch(() => { if (active) setPositions([]); });
        } else {
          setLinkedMarket(null);
          setPositions([]);
        }
      })
      .catch((err) => { if (active) { setQuestion(null); setError(err instanceof ApiError ? err.message : 'Could not load this commitment forecast.'); } })
      .finally(() => { if (active) setIsLoading(false); });
    return () => { active = false; };
  }, [id, token, user?.id]);

  async function submitForecast(event: React.FormEvent) {
    event.preventDefault();
    if (!token || !question || busy || !isContributor || isForecastClosed(question)) return;
    setBusy(true);
    setMessage(null);
    try {
      const next = await api.submitForecast(token, id, { probability_bps: probability, rationale: rationale.trim() });
      setQuestion(next);
      setRationale('');
      setError(null);
      setMessage('Forecast revision saved.');
      if (next.linked_market_id) {
        void api.getMarket(token, next.linked_market_id).then(setLinkedMarket).catch(() => setLinkedMarket(null));
      }
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'Could not save this forecast.');
    } finally {
      setBusy(false);
    }
  }

  async function resolve(outcome: ForecastQuestionOutcome) {
    if (!token || !question || !isResolver || busy || question.status === 'resolved' || question.status === 'cancelled') return;
    if (!validEvidenceUrl(evidenceUrl)) { setError('Enter a valid evidence URL (http or https) before resolving.'); return; }
    if (!window.confirm(`Record the outcome as ${outcome.replace(/_/g, ' ')}?`)) return;
    setMessage(null);
    setBusy(true);
    try {
      const next = await api.resolveForecastQuestion(token, id, { outcome, evidence_url: evidenceUrl.trim() });
      setQuestion(next);
      setError(null);
      setMessage('Commitment outcome saved.');
      if (next.linked_market_id) {
        void api.getMarket(token, next.linked_market_id).then(setLinkedMarket).catch(() => setLinkedMarket(null));
      }
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'Could not resolve this commitment.');
    } finally {
      setBusy(false);
    }
  }

  async function addExternalSignal(event: React.FormEvent) {
    event.preventDefault();
    if (!token) return;
    try {
      await api.createExternalSignal(token, id, signal);
      const next = await api.getForecastQuestion(token, id);
      setQuestion(next);
      setError(null);
      if (next.linked_market_id) {
        const nextMarket = await api.getMarket(token, next.linked_market_id);
        setLinkedMarket(nextMarket);
      }
    } catch (err) {
      setError(err instanceof ApiError ? err.message : 'Could not add the external signal.');
    }
  }

  async function reloadLinkedMarket() {
    if (!token || !question?.linked_market_id) return;
    const [nextMarket, nextPositions] = await Promise.all([
      api.getMarket(token, question.linked_market_id),
      api.getPositions(token),
    ]);
    setLinkedMarket(nextMarket);
    setPositions(nextPositions || []);
    await refreshUser();
  }

  if (isLoading) {
    return <LoadingState title="Loading commitment forecast" copy="Pulling the latest official internal forecast, rationale trail, and score state." />;
  }
  if (error && !question) {
    return <ErrorState title="Could not load commitment forecast" copy={error} />;
  }
  if (!question) {
    return <EmptyState title="Forecast question not found" copy="This commitment may have been removed or never existed." />;
  }

  return (
    <div className="stack-lg">
      <Card>
        <SectionHeader title={question.title} copy={question.description} action={<StatusPill status={question.status as any} />} />
        <div className="info-grid">
          <div className="stat-card">
            <span>Market signal</span>
            <strong>{linkedMarket ? formatBpsPercent(Math.round(linkedMarket.yes_price * 10000)) : 'Pending'}</strong>
            <small>Tradeable commitment signal derived from the paired market.</small>
          </div>
          <div className="stat-card">
            <span>Official internal forecast</span>
            <strong>{forecastProbabilityLabel(question.projection?.official_probability_bps, question.projection?.contributor_count)}</strong>
            <small>Median of the latest active contributor forecasts.</small>
          </div>
          <div className="stat-card">
            <span>Current risk</span>
            <strong>{forecastProbabilityLabel(question.projection?.current_risk_bps, question.projection?.contributor_count)}</strong>
            <small>Displayed as `1 - official forecast`.</small>
          </div>
          <div className="stat-card">
            <span>Shadow market</span>
            <strong>{question.linked_market_id ? 'Trade enabled' : 'Pending'}</strong>
            <small>Optional point-based market for comparison with the direct forecasts.</small>
          </div>
        </div>
        <div className="row row-wrap">
          <InlineNotice tone="neutral">Program {question.program}</InlineNotice>
          <InlineNotice tone="neutral">Resolver {question.resolver_name}</InlineNotice>
          <InlineNotice tone="neutral">Close {formatDate(question.closes_at)}</InlineNotice>
          <InlineNotice tone="neutral">Resolve {formatDate(question.resolves_at)}</InlineNotice>
        </div>
        <div className="stack-sm">
          <strong>Resolution rule</strong>
          <p>{question.resolution_rule}</p>
          {question.outcome ? <p>Final outcome: {question.outcome.replace(/_/g, ' ')} · {formatDate(question.resolved_at)}</p> : null}
          {question.evidence_url && validEvidenceUrl(question.evidence_url) ? <a href={question.evidence_url} target="_blank" rel="noopener noreferrer">Resolution evidence</a> : null}
        </div>
      </Card>

      {error ? <InlineNotice tone="error">{error}</InlineNotice> : null}
      {message ? <InlineNotice tone="success">{message}</InlineNotice> : null}

      <div className="two-column-layout">
        <Card className="stack-md">
          <SectionHeader title="Forecast update" copy="Submit a direct probability and explain why it changed. Revisions are append-only." />
          {isContributor && !isForecastClosed(question) ? (
            <form className="stack-md" onSubmit={submitForecast}>
              <Field label="Probability">
                <input className="input" type="range" aria-valuetext={formatBpsPercent(probability)} min={0} max={10000} step={100} value={probability} onChange={(event) => setProbability(Number(event.target.value))} />
              </Field>
              <InlineNotice tone="neutral">Draft probability: {formatBpsPercent(probability)}</InlineNotice>
              <Field label="Rationale">
                <TextArea value={rationale} onChange={(event) => setRationale(event.target.value)} placeholder="What changed? What evidence matters?" />
              </Field>
              <button className="primary-button" type="submit" disabled={busy}>{busy ? 'Saving...' : 'Save forecast revision'}</button>
            </form>
          ) : (
            <InlineNotice tone="warning">Only selected contributors can update this forecast while it remains open.</InlineNotice>
          )}
        </Card>

        <div className="stack-md">
          <InlineNotice tone="neutral">Optional: trade points to express conviction. The direct forecast is the official internal estimate.</InlineNotice>
          {linkedMarket && user && token ? <TradeTicket market={linkedMarket} token={token} user={user} positions={positions} onTraded={reloadLinkedMarket} /> : <InlineNotice tone="warning">The paired market is still being prepared.</InlineNotice>}
        </div>

        <Card className="stack-md">
          <SectionHeader title="Signal comparison" copy="The paired market and any external source stay secondary. The official internal forecast remains the canonical answer." />
          <div className="stack-sm">
            <div className="activity-row"><span>Official internal forecast</span><strong>{forecastProbabilityLabel(question.projection?.official_probability_bps, question.projection?.contributor_count)}</strong></div>
            {linkedMarket ? <div className="activity-row"><span>Paired market YES price</span><strong>{formatBpsPercent(Math.round(linkedMarket.yes_price * 10000))}</strong></div> : null}
            {question.external_signals?.map((item) => (
              <div className="activity-row" key={item.id}><span>{item.source}</span><strong>{formatBpsPercent(item.probability_bps)}</strong></div>
            ))}
          </div>
          {user?.is_admin ? (
            <form className="stack-md" onSubmit={addExternalSignal}>
              <Field label="External source"><input className="input" value={signal.source} onChange={(event) => setSignal((current) => ({ ...current, source: event.target.value }))} /></Field>
              <Field label="Probability (bps)"><input className="input" type="number" min={0} max={10000} step={100} value={signal.probability_bps} onChange={(event) => setSignal((current) => ({ ...current, probability_bps: Number(event.target.value) }))} /></Field>
              <Field label="Note"><TextArea value={signal.note} onChange={(event) => setSignal((current) => ({ ...current, note: event.target.value }))} /></Field>
              <button className="secondary-button" type="submit">Add external signal snapshot</button>
            </form>
          ) : null}
        </Card>
      </div>

      <Card>
        <SectionHeader title="Your recent rationale trail" copy="Only your available recent revisions are displayed. Individual records from others are withheld pending pilot access policy." />
        <div className="stack-sm">
          {ownForecastRecords(question.latest_rationales, user?.id).map((revision) => (
            <div className="question-card" key={revision.id}>
              <div className="row row-wrap"><strong>Your revision</strong><span>{formatBpsPercent(revision.probability_bps)} · {formatDate(revision.created_at)}</span></div>
              <p>{revision.rationale}</p>
            </div>
          ))}
        </div>
      </Card>

      <Card>
        <SectionHeader title="Your forecast score" copy="Individual scoring is private in the pilot view. Brier score rewards calibrated probability estimates." />
        <div className="stack-sm">
          {question.outcome === 'cancelled' ? <InlineNotice tone="neutral">Cancelled questions are not scored.</InlineNotice> : ownForecastRecords(question.scores, user?.id).length === 0 ? <InlineNotice tone="neutral">Your score appears after resolution if a forecast was recorded.</InlineNotice> : null}
          {(question.outcome === 'cancelled' ? [] : ownForecastRecords(question.scores, user?.id)).map((score) => (
            <div className="activity-row activity-row-rich" key={score.user_id}>
              <div>
                <strong>Your score</strong>
                <small>Probability at close: {formatBpsPercent(score.probability_bps)}</small>
              </div>
              <div className="stack-sm align-end">
                <strong>Brier {score.brier_score.toFixed(3)}</strong>
                {typeof score.neutral_baseline_brier === 'number' ? <small>Neutral baseline {score.neutral_baseline_brier.toFixed(3)}</small> : null}
                {typeof score.skill_vs_neutral === 'number' ? <small>Skill vs neutral {(score.skill_vs_neutral * 100).toFixed(0)}%</small> : null}
                <small>Coverage {(score.coverage_score * 100).toFixed(0)}%</small>
              </div>
            </div>
          ))}
        </div>
      </Card>

      {isResolver && question.status !== 'resolved' && question.status !== 'cancelled' ? (
        <Card>
          <SectionHeader title="Resolve commitment" copy="The resolver records the final outcome with evidence. Scoring and notifications use this final record." />
          <Field label="Evidence URL" hint="Link to the source that supports this outcome.">
            <input className="input" type="url" value={evidenceUrl} onChange={(event) => setEvidenceUrl(event.target.value)} placeholder="https://..." required />
          </Field>
          <div className="row row-wrap">
            <button disabled={busy || !validEvidenceUrl(evidenceUrl)} className="primary-button" type="button" onClick={() => resolve('delivered')}>Mark delivered</button>
            <button disabled={busy || !validEvidenceUrl(evidenceUrl)} className="secondary-button" type="button" onClick={() => resolve('not_delivered')}>Mark not delivered</button>
            <button disabled={busy || !validEvidenceUrl(evidenceUrl)} className="ghost-button" type="button" onClick={() => resolve('cancelled')}>Cancel</button>
          </div>
        </Card>
      ) : null}
    </div>
  );
}
