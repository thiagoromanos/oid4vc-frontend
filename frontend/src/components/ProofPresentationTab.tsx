import React, { useState, useEffect, useRef, useCallback } from 'react';
import { ShieldCheck, QrCode, RefreshCw, CheckCircle, AlertCircle, Copy, Info, Trash2, Clock, Check, XCircle, Plus, ChevronDown, ChevronUp, FileText, Bug, Code } from 'lucide-react';
import { QRCodeSVG } from 'qrcode.react';
import axios from 'axios';

export default function ProofPresentationTab({ storedCreds = [] }) {
  const [activeSubTab, setActiveSubTab] = useState('request'); // 'request' | 'history'

  // Form State
  const [selectedSupportedCredId, setSelectedSupportedCredId] = useState('');
  const generateUUID = () => {
    if (typeof crypto !== 'undefined' && crypto.randomUUID) {
      return crypto.randomUUID();
    }
    return 'xxxxxxxx-xxxx-4xxx-yxxx-xxxxxxxxxxxx'.replace(/[xy]/g, (c) => {
      const r = (Math.random() * 16) | 0;
      const v = c === 'x' ? r : (r & 0x3) | 0x8;
      return v.toString(16);
    });
  };

  const [presDefId, setPresDefId] = useState(generateUUID);
  const [name, setName] = useState('Proof Presentation Request');
  const [purpose, setPurpose] = useState('Present basic profile info');
  const [vctFilter, setVctFilter] = useState('');
  const [format, setFormat] = useState('vc+sd-jwt');
  const [proofAlgValues, setProofAlgValues] = useState('ES256, ES384, ES256K, EdDSA');
  const [kbAlgValues, setKbAlgValues] = useState('ES256, ES384, ES256K, EdDSA');

  // Fields / Attributes to request in presentation definition
  const [requestedFields, setRequestedFields] = useState([]);
  const [newFieldName, setNewFieldName] = useState('');

  // Active Presentation State
  const [creating, setCreating] = useState(false);
  const [presentationResult, setPresentationResult] = useState(null);
  const [copiedUri, setCopiedUri] = useState(false);
  const [pollingStatus, setPollingStatus] = useState(false);
  const [showRawJson, setShowRawJson] = useState(false);
  const [showPayloadPreview, setShowPayloadPreview] = useState(false);

  // History State
  const [historyRecords, setHistoryRecords] = useState([]);
  const [loadingHistory, setLoadingHistory] = useState(false);
  const [selectedHistoryRecord, setSelectedHistoryRecord] = useState(null);

  // Ref to track current presentation id for polling without re-creating intervals
  const [activePresentationId, setActivePresentationId] = useState<string | null>(null);
  const presentationIdRef = useRef<string | null>(null);

  // Helper to clean attribute names into valid JSONPath property names
  const cleanFieldName = (f) => {
    if (!f) return '';
    let str = String(f).trim();
    str = str.replace(/^\/+/, ''); // Remove leading slashes like /given_name -> given_name
    str = str.replace(/^\$\./, ''); // Remove leading $. if user typed $.given_name
    return str;
  };

  // Auto-fill VCT filter & attributes when a supported credential is selected
  useEffect(() => {
    if (selectedSupportedCredId) {
      const found = storedCreds.find(c => c.supported_cred_id === selectedSupportedCredId);
      if (found) {
        console.log('[DEBUG FRONTEND] Selected supported credential for presentation auto-fill:', found);
        if (found.vct) setVctFilter(found.vct);
        if (found.format) setFormat(found.format);
        setName(`Verification for ${found.supported_cred_id}`);

        // Extract attributes from sd_list or raw_record if present
        let extractedFields = [];
        if (Array.isArray(found.sd_list) && found.sd_list.length > 0) {
          extractedFields = found.sd_list.map(cleanFieldName).filter(Boolean);
        } else if (found.credential_metadata && found.credential_metadata.claims) {
          extractedFields = Object.keys(found.credential_metadata.claims).map(cleanFieldName).filter(Boolean);
        }

        if (extractedFields.length > 0) {
          setRequestedFields(extractedFields);
        }
      }
    }
  }, [selectedSupportedCredId, storedCreds]);

  const addRequestedField = () => {
    const cleaned = cleanFieldName(newFieldName);
    if (cleaned && !requestedFields.includes(cleaned)) {
      setRequestedFields([...requestedFields, cleaned]);
      setNewFieldName('');
    }
  };

  const removeRequestedField = (fieldToRemove) => {
    setRequestedFields(requestedFields.filter(f => f !== fieldToRemove));
  };

  // Helper to construct request payload preview
  const buildPayload = () => {
    let pres_def = null;
    let vp_formats = null;

    const parsedProofAlgs = proofAlgValues.split(',').map(a => a.trim()).filter(Boolean);
    const parsedKbAlgs = kbAlgValues.split(',').map(a => a.trim()).filter(Boolean);

    if (format === 'mso_mdoc') {
      const claims = requestedFields.length > 0
        ? requestedFields.map(f => ({ namespace: "org.iso.18013.5.1", claim_name: cleanFieldName(f) }))
        : [
            { namespace: "org.iso.18013.5.1", claim_name: "family_name" },
            { namespace: "org.iso.18013.5.1", claim_name: "given_name" },
            { namespace: "org.iso.18013.5.1", claim_name: "document_number" },
            { namespace: "org.iso.18013.5.1", claim_name: "issuing_country" },
            { namespace: "org.iso.18013.5.1", claim_name: "un_distinguishing_sign" },
            { namespace: "org.iso.18013.5.1", claim_name: "expiry_date" }
          ];

      vp_formats = { "mso_mdoc": { "alg": parsedProofAlgs.length > 0 ? parsedProofAlgs : ["ES256"] } };
      return {
        dcql_query: { credentials: [{ id: "mDL", format: "mso_mdoc", meta: { doctype_value: "org.iso.18013.5.1.mDL" }, claims }] },
        vp_formats
      };
    } else if (format === 'jwt_vp' || format === 'jwt_vc' || format === 'jwt_vc_json') {
      const fields = requestedFields.map(f => {
        const clean = cleanFieldName(f);
        return {
          name: clean,
          path: [`$.vc.credentialSubject.${clean}`, `$.credentialSubject.${clean}`],
          filter: { type: "string", pattern: "^.{1,64}$" }
        };
      });

      pres_def = {
        id: presDefId.trim() || 'pres_def_id',
        purpose: purpose.trim() || 'Present basic profile info',
        format: {
          "jwt_vc_json": { "alg": parsedProofAlgs.length > 0 ? parsedProofAlgs : ["ES256"] },
          "jwt_vp_json": { "alg": parsedProofAlgs.length > 0 ? parsedProofAlgs : ["ES256"] },
          "jwt_vc": { "alg": parsedProofAlgs.length > 0 ? parsedProofAlgs : ["ES256"] },
          "jwt_vp": { "alg": parsedProofAlgs.length > 0 ? parsedProofAlgs : ["ES256"] }
        },
        input_descriptors: [
          {
            id: 'input_descriptor_1',
            name: name.trim() || 'Profile',
            purpose: purpose.trim() || 'Present basic profile info',
            constraints: { fields: fields }
          }
        ]
      };

      vp_formats = {
        "jwt_vc": { "alg": parsedProofAlgs.length > 0 ? parsedProofAlgs : ["ES256", "EdDSA"] },
        "jwt_vp": { "alg": parsedProofAlgs.length > 0 ? parsedProofAlgs : ["ES256", "EdDSA"] },
        "jwt_vc_json": { "alg": parsedProofAlgs.length > 0 ? parsedProofAlgs : ["ES256", "EdDSA"] },
        "jwt_vp_json": { "alg": parsedProofAlgs.length > 0 ? parsedProofAlgs : ["ES256", "EdDSA"] }
      };

      return { pres_def, vp_formats };
    } else {
      const fields: any[] = [
        {
          path: ["$.vct"],
          filter: {
            type: "string",
            ...(vctFilter.trim() ? { pattern: `^${vctFilter.trim()}$` } : {})
          }
        }
      ];

      requestedFields.forEach(field => {
        const clean = cleanFieldName(field);
        if (clean && clean !== 'vct') {
          fields.push({ path: [`$.${clean}`] });
        }
      });

      const inputDescriptor = {
        id: "ID Card",
        name: name.trim() || 'Profile',
        purpose: purpose.trim() || 'Present basic profile info',
        format: { "vc+sd-jwt": {} },
        constraints: {
          limit_disclosure: "required",
          fields: fields
        }
      };

      pres_def = {
        id: presDefId.trim() || 'pres_def_id',
        name: name.trim() || 'Presentation Definition',
        purpose: purpose.trim() || 'Present basic profile info',
        input_descriptors: [inputDescriptor]
      };

      vp_formats = {
        "vc+sd-jwt": {
          "sd-jwt_alg_values": parsedProofAlgs.length > 0 ? parsedProofAlgs : ["ES256", "ES384"],
          "kb-jwt_alg_values": parsedKbAlgs.length > 0 ? parsedKbAlgs : ["ES256", "ES384"]
        }
      };

      return { pres_def };
    }
  };

  // Handle Create Presentation Request matching acapy-plugins reference demo EXACTLY
  const handleCreateRequest = async (e) => {
    e.preventDefault();
    setCreating(true);
    setPresentationResult(null);
    setShowRawJson(false);

    try {
      let pres_def = null;
      let vp_formats = null;
      let dcql_query_id = null;

      if (format === 'mso_mdoc') {
        const payloadData = buildPayload();
        const dcqlRes = await axios.post('/api/dcql-query/create', payloadData.dcql_query);
        dcql_query_id = dcqlRes.data.dcql_query_id;
        vp_formats = payloadData.vp_formats;
      } else {
        const payloadData = buildPayload();
        pres_def = payloadData.pres_def;
        vp_formats = payloadData.vp_formats;
      }

      console.log('[DEBUG FRONTEND] Creating presentation request:', { pres_def, dcql_query_id, vp_formats });

      const res = await axios.post('/api/presentation-request/create', {
        pres_def,
        dcql_query_id,
        vp_formats
      });

      console.log('[DEBUG FRONTEND] Presentation request created successfully:', res.data);
      const result = res.data;
      presentationIdRef.current = result.presentation_id;
      setActivePresentationId(result.presentation_id);
      setPresentationResult(result);
      fetchHistory();
    } catch (err) {
      console.error('[DEBUG FRONTEND] Failed to create presentation request:', err);
      setPresentationResult({
        error: err.response?.data?.error || err.message
      });
    } finally {
      setCreating(false);
    }
  };

  const fetchHistory = useCallback(async () => {
    setLoadingHistory(true);
    try {
      const res = await axios.get('/api/presentation/records');
      console.log('[DEBUG FRONTEND] Presentation history response:', res.data);
      if (Array.isArray(res.data)) {
        setHistoryRecords(res.data);
      } else {
        setHistoryRecords([]);
      }
    } catch (err) {
      console.error('[DEBUG FRONTEND] Failed to fetch presentation history:', err);
      setHistoryRecords([]);
    } finally {
      setLoadingHistory(false);
    }
  }, []);

  // Poll presentation status from ACA-Py via the backend record endpoint.
  const pollPresentationStatus = useCallback(async (presId, { silent }: { silent?: boolean } = {}) => {
    if (!presId) return;
    if (!silent) setPollingStatus(true);
    try {
      const res = await axios.get(`/api/presentation/records/${presId}`);
      console.log(`[DEBUG FRONTEND] Poll presentation status for ${presId}:`, res.data);
      if (res.data) {
        const newStatus = res.data.status || res.data.state;
        setPresentationResult(prev => {
          if (!prev) {
            return {
              presentation_id: presId,
              presentationRecord: res.data,
              status: newStatus
            };
          }
          return {
            ...prev,
            presentationRecord: res.data,
            status: newStatus
          };
        });
        if (newStatus === 'presentation-valid' || newStatus === 'presentation-invalid') {
          fetchHistory();
        }
      }
    } catch (err) {
      console.error('[DEBUG FRONTEND] Status check error:', err);
    } finally {
      if (!silent) setPollingStatus(false);
    }
  }, [fetchHistory]);

  // Get current record normalized
  const getCurrentRecord = () => {
    if (!presentationResult) return null;
    return presentationResult.presentationRecord || presentationResult;
  };

  const currentRecord = getCurrentRecord();
  const currentStatus = currentRecord?.status || currentRecord?.state || presentationResult?.status;
  const isTerminalState = currentStatus === 'presentation-valid' || currentStatus === 'presentation-invalid';

  // Poll ACA-Py through the backend until the presentation reaches a terminal state.
  useEffect(() => {
    if (!activePresentationId || isTerminalState) return;

    pollPresentationStatus(activePresentationId, { silent: true });
    const interval = setInterval(() => {
      pollPresentationStatus(activePresentationId, { silent: true });
    }, 2000);

    return () => clearInterval(interval);
  }, [activePresentationId, isTerminalState, pollPresentationStatus]);

  // Listen for real-time presentation status from ACA-Py webhooks via Server-Sent Events (SSE)
  useEffect(() => {
    if (!activePresentationId || isTerminalState) return;

    console.log(`[FRONTEND] Subscribing to SSE webhook events for presentation: ${activePresentationId}`);
    const presDefParam = presentationResult?.pres_def_id || presentationResult?.raw?.pres_def_id;
    const sseUrl = `/api/events?presentation_id=${encodeURIComponent(activePresentationId)}${presDefParam ? `&pres_def_id=${encodeURIComponent(presDefParam)}` : ''}`;
    const eventSource = new EventSource(sseUrl);

    eventSource.onmessage = (event) => {
      try {
        const payload = JSON.parse(event.data);
        console.log('[FRONTEND] Received SSE webhook event:', payload);
        const newStatus = payload.status || payload.state;
        if (!newStatus) return;
        if (payload.topic === 'oid4vp' || payload.presentation_id === activePresentationId) {
          const claims = payload.verified_claims;
          const verified = payload.verified;

          setPresentationResult(prev => {
            const prevRec = prev?.presentationRecord || prev || {};
            return {
              ...prev,
              presentation_id: activePresentationId,
              status: newStatus,
              verified: verified !== undefined ? verified : prevRec.verified,
              verified_claims: claims || prevRec.verified_claims,
              presentationRecord: {
                ...prevRec,
                status: newStatus,
                verified: verified !== undefined ? verified : prevRec.verified,
                verified_claims: claims || prevRec.verified_claims,
                raw_record: payload.data || prevRec.raw_record
              }
            };
          });

          // If reached terminal state, refresh history list
          if (newStatus === 'presentation-valid' || newStatus === 'presentation-invalid') {
            fetchHistory();
          }
        }
      } catch (err) {
        console.error('[FRONTEND] Error parsing SSE event:', err);
      }
    };

    eventSource.onerror = (err) => {
      console.warn('[FRONTEND] SSE connection notice:', err);
    };

    return () => {
      console.log(`[FRONTEND] Closing SSE connection for ${activePresentationId}`);
      eventSource.close();
    };
  }, [activePresentationId, isTerminalState, presentationResult?.pres_def_id, presentationResult?.raw?.pres_def_id, fetchHistory]);

  useEffect(() => {
    if (activeSubTab === 'history') {
      fetchHistory();
    }
  }, [activeSubTab, fetchHistory]);

  const handleDeletePresentation = async (presId) => {
    if (!window.confirm(`Delete presentation record ${presId}?`)) return;
    try {
      await axios.delete(`/api/presentation/records/${presId}`);
      fetchHistory();
      if (presentationResult?.presentation_id === presId || presentationIdRef.current === presId || activePresentationId === presId) {
        presentationIdRef.current = null;
        setActivePresentationId(null);
        setPresentationResult(null);
      }
    } catch (err) {
      alert('Delete failed: ' + (err.response?.data?.error || err.message));
    }
  };

  const copyToClipboard = (text) => {
    navigator.clipboard.writeText(text);
    setCopiedUri(true);
    setTimeout(() => setCopiedUri(false), 2000);
  };

  const renderStatusBadge = (status, verified) => {
    if (status === 'presentation-valid' || verified) {
      return (
        <span className="badge badge-success" style={{ display: 'inline-flex', alignItems: 'center', gap: '6px', padding: '6px 12px', fontSize: '0.85rem' }}>
          <CheckCircle className="w-4 h-4 text-emerald-400" /> Verified Valid
        </span>
      );
    }
    if (status === 'presentation-invalid') {
      return (
        <span className="badge badge-danger" style={{ display: 'inline-flex', alignItems: 'center', gap: '6px', padding: '6px 12px', fontSize: '0.85rem' }}>
          <XCircle className="w-4 h-4 text-red-400" /> Verification Failed
        </span>
      );
    }
    if (status === 'request-retrieved') {
      return (
        <span className="badge badge-warning" style={{ display: 'inline-flex', alignItems: 'center', gap: '6px', padding: '6px 12px', fontSize: '0.85rem' }}>
          <Clock className="w-4 h-4 text-amber-400 animate-pulse" /> Wallet Retrieved Request
        </span>
      );
    }
    return (
      <span className="badge badge-info" style={{ display: 'inline-flex', alignItems: 'center', gap: '6px', padding: '6px 12px', fontSize: '0.85rem' }}>
        <Clock className="w-4 h-4 text-blue-400 animate-spin" /> Awaiting Wallet Presentation
      </span>
    );
  };

  // Helper to extract claims from record
  const getReceivedClaims = (rec) => {
    if (!rec) return {};
    const rawClaims = rec.verified_claims || rec.matched_credentials || rec.raw_record?.verified_claims || rec.raw_record?.matched_credentials || {};
    if (typeof rawClaims !== 'object' || rawClaims === null) return {};

    // If claims are nested inside input descriptor keys (e.g. { "ID Card": { ...claims } })
    const keys = Object.keys(rawClaims);
    if (keys.length === 1 && typeof rawClaims[keys[0]] === 'object' && rawClaims[keys[0]] !== null && !Array.isArray(rawClaims[keys[0]])) {
      return rawClaims[keys[0]];
    }

    return rawClaims;
  };

  const receivedClaims = getReceivedClaims(currentRecord);
  const hasClaims = Object.keys(receivedClaims).length > 0;

  return (
    <div className="tab-content">
      {/* Sub-navigation tabs */}
      <div style={{ display: 'flex', gap: '12px', marginBottom: '20px' }}>
        <button
          type="button"
          className={`btn ${activeSubTab === 'request' ? 'btn-primary' : 'btn-secondary'}`}
          onClick={() => setActiveSubTab('request')}
        >
          <QrCode className="w-4 h-4" /> Request Proof (OID4VP)
        </button>
        <button
          type="button"
          className={`btn ${activeSubTab === 'history' ? 'btn-primary' : 'btn-secondary'}`}
          onClick={() => setActiveSubTab('history')}
        >
          <Clock className="w-4 h-4" /> Presentation History ({historyRecords.length})
        </button>
      </div>

      {activeSubTab === 'request' && (
        <div className="card">
          <div className="card-title">
            <ShieldCheck className="w-5 h-5 text-indigo-400" />
            <span>Create Proof Presentation Request (OID4VP)</span>
          </div>
          <p className="card-subtitle">
            Configure an OID4VP presentation definition request to receive and verify credentials (such as SD-JWT VCs) from a holder&#39;s wallet (e.g. Paradym Wallet / Sphereon Wallet).
          </p>

          <form onSubmit={handleCreateRequest} style={{ marginBottom: '24px' }}>
            <div className="form-grid">
              {/* Optional Credential Template Auto-Fill */}
              <div className="form-group" style={{ gridColumn: 'span 2' }}>
                <label>Auto-fill from Supported Credential (Optional)</label>
                <select
                  value={selectedSupportedCredId}
                  onChange={(e) => setSelectedSupportedCredId(e.target.value)}
                >
                  <option value="">-- Custom Presentation Request --</option>
                  {storedCreds.map((cred) => (
                    <option key={cred.supported_cred_id} value={cred.supported_cred_id}>
                      {cred.supported_cred_id} ({cred.vct})
                    </option>
                  ))}
                </select>
              </div>

              <div className="form-group">
                <label>Presentation Definition ID</label>
                <input
                  type="text"
                  value={presDefId}
                  onChange={(e) => setPresDefId(e.target.value)}
                  placeholder="e.g. pres_def_university_degree"
                  required
                />
              </div>

              <div className="form-group">
                <label>Format</label>
                <select value={format} onChange={(e) => setFormat(e.target.value)}>
                  <option value="vc+sd-jwt">vc+sd-jwt (SD-JWT Verifiable Credential)</option>
                  <option value="jwt_vp">jwt_vp (W3C JWT Verifiable Presentation)</option>
                  <option value="mso_mdoc">mso_mdoc (Mobile Driving License / mDoc)</option>
                </select>
              </div>

              <div className="form-group">
                <label>Request Name</label>
                <input
                  type="text"
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  placeholder="e.g. Profile"
                  required
                />
              </div>

              <div className="form-group">
                <label>Purpose</label>
                <input
                  type="text"
                  value={purpose}
                  onChange={(e) => setPurpose(e.target.value)}
                  placeholder="e.g. Present basic profile info"
                  required
                />
              </div>

              <div className="form-group" style={{ gridColumn: 'span 2' }}>
                <label>Target VCT Filter (Verifiable Credential Type)</label>
                <input
                  type="text"
                  value={vctFilter}
                  onChange={(e) => setVctFilter(e.target.value)}
                  placeholder="e.g. ExampleIDCard or https://example.com/id"
                />
              </div>

              <div className="form-group">
                <label>Supported Proof Algorithms (sd-jwt_alg_values / alg)</label>
                <input
                  type="text"
                  value={proofAlgValues}
                  onChange={(e) => setProofAlgValues(e.target.value)}
                  placeholder="ES256, ES384, ES256K, EdDSA"
                  required
                />
              </div>

              <div className="form-group">
                <label>Key Binding Algorithms (kb-jwt_alg_values)</label>
                <input
                  type="text"
                  value={kbAlgValues}
                  onChange={(e) => setKbAlgValues(e.target.value)}
                  placeholder="ES256, ES384, ES256K, EdDSA"
                  required
                />
              </div>

              {/* Requested Claims / Attributes Builder */}
              <div className="form-group" style={{ gridColumn: 'span 2' }}>
                <label>Requested Credential Attributes / Claims (Optional)</label>
                <div style={{ display: 'flex', gap: '8px', marginBottom: '10px' }}>
                  <input
                    type="text"
                    placeholder="Attribute key (e.g. given_name, family_name)"
                    value={newFieldName}
                    onChange={(e) => setNewFieldName(e.target.value)}
                    onKeyDown={(e) => {
                      if (e.key === 'Enter') {
                        e.preventDefault();
                        addRequestedField();
                      }
                    }}
                  />
                  <button
                    type="button"
                    className="btn btn-secondary"
                    onClick={addRequestedField}
                    style={{ whiteSpace: 'nowrap' }}
                  >
                    <Plus className="w-4 h-4" /> Add Field
                  </button>
                </div>

                {requestedFields.length > 0 ? (
                  <div style={{ display: 'flex', flexWrap: 'wrap', gap: '8px' }}>
                    {requestedFields.map((field) => (
                      <span key={field} className="field-tag">
                        <code>$.{cleanFieldName(field)}</code>
                        <button
                          type="button"
                          className="field-tag-remove"
                          onClick={() => removeRequestedField(field)}
                          title="Remove field"
                        >
                          &times;
                        </button>
                      </span>
                    ))}
                  </div>
                ) : (
                  <p style={{ fontSize: '0.75rem', color: 'var(--text-muted)', margin: 0 }}>
                    Matches standard SD-JWT credentials. The verifier will verify issuer signature, key binding, and nonces.
                  </p>
                )}
              </div>
            </div>

            <div style={{ marginTop: '20px', display: 'flex', justifyContent: 'flex-end', gap: '12px' }}>
              <button
                type="button"
                className="btn btn-secondary"
                onClick={() => setShowPayloadPreview(!showPayloadPreview)}
              >
                <Code className="w-4 h-4" />
                {showPayloadPreview ? 'Hide Payload JSON' : 'Preview Payload JSON'}
              </button>

              <button
                type="submit"
                className="btn btn-primary"
                disabled={creating}
                style={{ background: 'var(--gradient-brand)' }}
              >
                <QrCode className={`w-4 h-4 ${creating ? 'animate-spin' : ''}`} />
                {creating ? 'Creating OID4VP Request...' : 'Generate Presentation QR Code'}
              </button>
            </div>
          </form>

          {showPayloadPreview && (
            <div style={{ marginTop: '20px', marginBottom: '20px' }}>
              <h5 style={{ fontSize: '0.85rem', color: 'var(--text-secondary)', marginBottom: '8px' }}>Payload Preview to ACA-Py:</h5>
              <pre>{JSON.stringify(buildPayload(), null, 2)}</pre>
            </div>
          )}

          {/* Error Banner */}
          {presentationResult && presentationResult.error && (
            <div className="banner banner-danger" style={{ marginBottom: '20px' }}>
              <AlertCircle className="w-5 h-5" />
              <div>
                <strong>Error Creating Request:</strong>
                <p style={{ fontSize: '0.85rem', marginTop: '4px' }}>{presentationResult.error}</p>
              </div>
            </div>
          )}

          {/* Active Presentation Result Card & QR Display */}
          {presentationResult && (presentationResult.request_uri || presentationResult.presentation_id) && (
            <div className="result-panel">
              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: '20px', flexWrap: 'wrap', gap: '12px' }}>
                <div style={{ display: 'flex', alignItems: 'center', gap: '10px' }}>
                  <ShieldCheck className="w-6 h-6" />
                  <h3 style={{ fontSize: '1.1rem', fontWeight: 600, color: 'var(--text-primary)', margin: 0 }}>
                    Active OID4VP Presentation Request
                  </h3>
                </div>

                <div style={{ display: 'flex', alignItems: 'center', gap: '10px' }}>
                  {renderStatusBadge(currentStatus, currentRecord?.verified)}
                  <button
                    type="button"
                    className="btn btn-secondary"
                    onClick={() => pollPresentationStatus(presentationResult.presentation_id || currentRecord?.presentation_id)}
                    disabled={pollingStatus}
                    style={{ padding: '6px 12px', fontSize: '0.8rem' }}
                  >
                    <RefreshCw className={`w-3.5 h-3.5 ${pollingStatus ? 'animate-spin' : ''}`} />
                    Refresh Status
                  </button>
                </div>
              </div>

              {/* QR Code and URI display */}
              {presentationResult.request_uri && (
                <div style={{ display: 'flex', gap: '24px', flexWrap: 'wrap', alignItems: 'center', marginBottom: '24px' }}>
                  <div
                    style={{
                      background: 'white',
                      padding: '16px',
                      borderRadius: '16px',
                      display: 'inline-flex',
                      boxShadow: '0 10px 25px rgba(0,0,0,0.3)'
                    }}
                  >
                    <QRCodeSVG
                      value={presentationResult.request_uri}
                      size={220}
                      level="M"
                      includeMargin={false}
                    />
                  </div>

                  <div style={{ flex: 1, minWidth: '280px' }}>
                    <h4 style={{ fontSize: '0.95rem', fontWeight: 600, color: 'var(--text-primary)', marginBottom: '8px' }}>
                      Scan with Wallet App (Paradym / Sphereon)
                    </h4>
                    <p style={{ fontSize: '0.85rem', color: 'var(--text-secondary)', marginBottom: '16px', lineHeight: 1.5 }}>
                      Open your wallet app, select <em>Scan QR</em>, and present the requested credential proof.
                    </p>

                    <div className="form-group">
                      <label>Presentation Request URI (request_uri)</label>
                      <div className="input-with-button">
                        <input
                          type="text"
                          readOnly
                          value={presentationResult.request_uri}
                          style={{ fontFamily: 'monospace', fontSize: '0.8rem' }}
                        />
                        <button
                          type="button"
                          className="btn btn-secondary"
                          onClick={() => copyToClipboard(presentationResult.request_uri)}
                        >
                          {copiedUri ? <Check className="w-4 h-4" /> : <Copy className="w-4 h-4" />}
                          {copiedUri ? 'Copied!' : 'Copy'}
                        </button>
                      </div>
                    </div>

                    <div style={{ marginTop: '12px', fontSize: '0.8rem', color: 'var(--text-muted)', display: 'flex', alignItems: 'center', justifyContent: 'space-between', flexWrap: 'wrap', gap: '8px' }}>
                      <div>
                        <strong>Presentation ID:</strong>{' '}
                        <code style={{ color: 'var(--code-color)' }}>{presentationResult.presentation_id || currentRecord?.presentation_id}</code>
                      </div>

                      <button
                        type="button"
                        className="btn btn-secondary"
                        style={{ fontSize: '0.75rem', padding: '4px 10px' }}
                        onClick={() => setShowRawJson(!showRawJson)}
                      >
                        <FileText className="w-3.5 h-3.5" />
                        {showRawJson ? 'Hide Request Response JSON' : 'View Request Response JSON'}
                        {showRawJson ? <ChevronUp className="w-3.5 h-3.5" /> : <ChevronDown className="w-3.5 h-3.5" />}
                      </button>
                    </div>

                    {showRawJson && (
                      <div style={{ marginTop: '14px' }}>
                        <h5 style={{ fontSize: '0.8rem', color: 'var(--text-secondary)', marginBottom: '6px' }}>Presentation Request ACA-Py Response:</h5>
                        <pre style={{ maxHeight: '250px', overflowY: 'auto' }}>
                          {JSON.stringify(presentationResult, null, 2)}
                        </pre>
                      </div>
                    )}
                  </div>
                </div>
              )}

              {/* SUCCESS RESULT CARD: Verified Data Received from Holder */}
              {(currentStatus === 'presentation-valid' || currentRecord?.verified || hasClaims) && (
                <div
                  style={{
                    marginTop: '20px',
                    padding: '20px',
                    background: 'rgba(5, 150, 105, 0.06)',
                    border: '1px solid rgba(5, 150, 105, 0.25)',
                    borderRadius: 'var(--radius-md)',
                  }}
                >
                  <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', marginBottom: '16px' }}>
                    <h4 style={{ color: 'var(--accent-success)', display: 'flex', alignItems: 'center', gap: '8px', fontSize: '1.05rem', fontWeight: 600, margin: 0 }}>
                      <CheckCircle className="w-5 h-5" />
                      Presentation Verified &amp; Data Received from Holder
                    </h4>

                    <button
                      type="button"
                      className="btn btn-secondary"
                      onClick={() => setShowRawJson(!showRawJson)}
                      style={{ fontSize: '0.75rem', padding: '4px 10px' }}
                    >
                      <FileText className="w-3.5 h-3.5" />
                      {showRawJson ? 'Hide Raw JSON' : 'View Raw JSON'}
                      {showRawJson ? <ChevronUp className="w-3.5 h-3.5" /> : <ChevronDown className="w-3.5 h-3.5" />}
                    </button>
                  </div>

                  {/* Formatted Claims Table */}
                  {hasClaims ? (
                    <table className="claims-table">
                      <thead>
                        <tr>
                          <th>Claim / Attribute</th>
                          <th>Presented Value</th>
                        </tr>
                      </thead>
                      <tbody>
                        {Object.entries(receivedClaims).map(([key, val]) => (
                          <tr key={key}>
                            <td><code>{key}</code></td>
                            <td>
                              {typeof val === 'object' && val !== null ? (
                                <pre style={{ margin: 0, fontSize: '0.8rem' }}>
                                  {JSON.stringify(val, null, 2)}
                                </pre>
                              ) : (
                                String(val)
                              )}
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  ) : (
                    <p style={{ fontSize: '0.85rem', color: 'var(--accent-success)' }}>
                      Presentation verified successfully.
                    </p>
                  )}

                  {/* Optional Raw JSON Inspector */}
                  {showRawJson && (
                    <div style={{ marginTop: '16px' }}>
                      <label style={{ fontSize: '0.8rem', color: 'var(--text-secondary)', marginBottom: '4px', display: 'block' }}>
                        Raw Verified Claims &amp; ACA-Py Record:
                      </label>
                      <pre style={{ maxHeight: '300px', overflowY: 'auto' }}>
                        {JSON.stringify(currentRecord, null, 2)}
                      </pre>
                    </div>
                  )}
                </div>
              )}

              {currentStatus === 'presentation-invalid' && (
                <div style={{ marginTop: '16px' }}>
                  <h4 style={{ color: 'var(--accent-danger)', margin: '0 0 10px' }}>Presentation status</h4>
                  {renderStatusBadge(currentStatus, false)}
                  {hasClaims && (
                    <table className="claims-table" style={{ marginTop: '12px' }}>
                      <thead><tr><th>Claim / Attribute</th><th>Presented Value</th></tr></thead>
                      <tbody>{Object.entries(receivedClaims).map(([key, val]) => (
                        <tr key={key}><td><code>{key}</code></td><td>{typeof val === 'object' && val !== null ? <pre style={{ margin: 0 }}>{JSON.stringify(val, null, 2)}</pre> : String(val)}</td></tr>
                      ))}</tbody>
                    </table>
                  )}
                </div>
              )}

              {/* Errors section if presentation invalid */}
              {(currentStatus === 'presentation-invalid' || (currentRecord?.errors && currentRecord.errors.length > 0)) && (
                <div
                  style={{
                    marginTop: '20px',
                    padding: '16px',
                    background: 'rgba(220, 38, 38, 0.06)',
                    border: '1px solid rgba(220, 38, 38, 0.25)',
                    borderRadius: 'var(--radius-md)'
                  }}
                >
                  <h4 style={{ color: 'var(--accent-danger)', display: 'flex', alignItems: 'center', gap: '8px', fontSize: '0.95rem', fontWeight: 600, marginBottom: '8px', margin: 0 }}>
                    <AlertCircle className="w-4 h-4" /> Verification Failed / Errors
                  </h4>
                  <ul style={{ paddingLeft: '20px', color: 'var(--accent-danger)', fontSize: '0.85rem', marginTop: '8px' }}>
                    {currentRecord?.errors && currentRecord.errors.length > 0 ? (
                      currentRecord.errors.map((err, idx) => (
                        <li key={idx}>{typeof err === 'object' ? JSON.stringify(err) : String(err)}</li>
                      ))
                    ) : (
                      <li>Holder presentation failed or did not match descriptor constraints.</li>
                    )}
                  </ul>

                  <div style={{ marginTop: '12px' }}>
                    <button
                      type="button"
                      className="btn btn-secondary"
                      onClick={() => setShowRawJson(!showRawJson)}
                      style={{ fontSize: '0.75rem', padding: '4px 10px' }}
                    >
                      <Bug className="w-3.5 h-3.5" />
                      {showRawJson ? 'Hide Debug Details' : 'View Debug Details / Raw Record'}
                    </button>
                    {showRawJson && (
                      <pre style={{ marginTop: '8px', maxHeight: '300px', overflowY: 'auto' }}>
                        {JSON.stringify(currentRecord, null, 2)}
                      </pre>
                    )}
                  </div>
                </div>
              )}
            </div>
          )}
        </div>
      )}

      {/* History Sub-tab */}
      {activeSubTab === 'history' && (
        <div className="card">
          <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: '16px' }}>
            <div className="card-title" style={{ margin: 0 }}>
              <Clock className="w-5 h-5 text-blue-400" />
              <span>Proof Presentation Request History</span>
            </div>

            <button
              type="button"
              className="btn btn-secondary"
              onClick={fetchHistory}
              disabled={loadingHistory}
            >
              <RefreshCw className={`w-4 h-4 ${loadingHistory ? 'animate-spin' : ''}`} />
              Refresh
            </button>
          </div>

          {loadingHistory ? (
            <div className="banner banner-info">
              <Info className="w-5 h-5" /> Loading presentation records...
            </div>
          ) : historyRecords.length === 0 ? (
            <div className="banner banner-info">
              <Info className="w-5 h-5" /> No presentation requests created yet. Use the &quot;Request Proof&quot; tab to generate one!
            </div>
          ) : (
            <div className="table-responsive" style={{ overflowX: 'auto' }}>
              <table className="data-table" style={{ width: '100%', borderCollapse: 'collapse' }}>
                <thead>
                  <tr>
                    <th>Created</th>
                    <th>Presentation ID</th>
                    <th>Definition ID</th>
                    <th>Status</th>
                    <th>Verified Claims</th>
                    <th style={{ textAlign: 'right' }}>Actions</th>
                  </tr>
                </thead>
                <tbody>
                  {historyRecords.map((item) => {
                    const claimsObj = getReceivedClaims(item);
                    const claimCount = Object.keys(claimsObj).length;

                    return (
                      <tr key={item.presentation_id || item._id}>
                        <td style={{ fontSize: '0.8rem', color: 'var(--text-muted)', whiteSpace: 'nowrap' }}>
                          {new Date(item.createdAt).toLocaleString()}
                        </td>
                        <td style={{ fontFamily: 'monospace', fontSize: '0.8rem', color: 'var(--code-color)' }}>
                          {item.presentation_id ? item.presentation_id.substring(0, 16) + '...' : 'N/A'}
                        </td>
                        <td style={{ fontSize: '0.85rem' }}>
                          {item.pres_def_id || 'N/A'}
                        </td>
                        <td>
                          {renderStatusBadge(item.status, item.verified)}
                        </td>
                        <td style={{ fontSize: '0.8rem' }}>
                          {claimCount > 0 ? (
                            <span style={{ color: 'var(--claims-value-color)', fontWeight: 600 }}>
                              {claimCount} claims received
                            </span>
                          ) : (
                            <span style={{ color: 'var(--text-muted)' }}>None</span>
                          )}
                        </td>
                        <td style={{ textAlign: 'right', whiteSpace: 'nowrap' }}>
                          <button
                            type="button"
                            className="btn btn-secondary"
                            style={{ padding: '4px 8px', fontSize: '0.75rem', marginRight: '6px' }}
                            onClick={() => setSelectedHistoryRecord(item)}
                          >
                            <QrCode className="w-3.5 h-3.5" /> View Details
                          </button>
                          <button
                            type="button"
                            className="btn btn-danger"
                            style={{ padding: '4px 8px', fontSize: '0.75rem' }}
                            onClick={() => handleDeletePresentation(item.presentation_id)}
                          >
                            <Trash2 className="w-3.5 h-3.5" />
                          </button>
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          )}
        </div>
      )}

      {selectedHistoryRecord && (
        <div role="presentation" onClick={(event) => { if (event.target === event.currentTarget) setSelectedHistoryRecord(null); }} style={{ position: 'fixed', inset: 0, zIndex: 1000, display: 'flex', alignItems: 'center', justifyContent: 'center', padding: '24px', background: 'rgba(0, 0, 0, 0.68)' }}>
          <div role="dialog" aria-modal="true" aria-labelledby="presentation-modal-title" className="card" style={{ width: 'min(100%, 960px)', maxHeight: '90vh', overflowY: 'auto', borderColor: 'var(--border-focus)', boxShadow: '0 24px 80px rgba(0,0,0,.45)' }}>
            <div className="card-title" style={{ justifyContent: 'space-between', gap: '16px' }}>
              <span id="presentation-modal-title">Presentation details</span>
              <button type="button" className="btn btn-secondary btn-sm" onClick={() => setSelectedHistoryRecord(null)}>Close</button>
            </div>
            <p style={{ marginTop: '16px', overflowWrap: 'anywhere' }}>Presentation ID: <code>{selectedHistoryRecord.presentation_id}</code></p>
            <p>Status: {renderStatusBadge(selectedHistoryRecord.status, selectedHistoryRecord.verified)}</p>
            <h4>Presented claims</h4>
            {Object.keys(getReceivedClaims(selectedHistoryRecord)).length ? (
              <table className="claims-table"><thead><tr><th>Claim / Attribute</th><th>Presented Value</th></tr></thead><tbody>
                {Object.entries(getReceivedClaims(selectedHistoryRecord)).map(([key, val]) => <tr key={key}><td><code>{key}</code></td><td>{typeof val === 'object' && val !== null ? <pre style={{ margin: 0, whiteSpace: 'pre-wrap' }}>{JSON.stringify(val, null, 2)}</pre> : String(val)}</td></tr>)}
              </tbody></table>
            ) : <p style={{ color: 'var(--text-muted)' }}>No claims received.</p>}
            <h4 style={{ marginTop: '20px' }}>Raw presentation response</h4>
            <pre style={{ maxHeight: '360px', overflow: 'auto', whiteSpace: 'pre-wrap', overflowWrap: 'anywhere' }}>{JSON.stringify(selectedHistoryRecord.raw_record || selectedHistoryRecord, null, 2)}</pre>
          </div>
        </div>
      )}
    </div>
  );
}
