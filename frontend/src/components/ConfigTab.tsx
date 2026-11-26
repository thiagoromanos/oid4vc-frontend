import React, { useState } from 'react';
import { Server, Key, UserPlus, Copy, CheckCircle, ShieldAlert, Sparkles, Terminal } from 'lucide-react';
import axios from 'axios';

function initialCustomHeaders(config) {
  if (Array.isArray(config.customHeaders) && config.customHeaders.length > 0) {
    return config.customHeaders.map((h) => ({
      name: h.name || '',
      value: h.value || '',
    }));
  }
  // Seed from legacy adminApiKey so existing setups remain editable
  if (config.adminApiKey) {
    return [{ name: 'apikey', value: config.adminApiKey }];
  }
  return [];
}

export default function ConfigTab({ config, fetchConfig }) {
  const [acapyUrl, setAcapyUrl] = useState(config.acapyUrl || 'http://issuer:3001');
  const [bearerToken, setBearerToken] = useState(config.bearerToken || '');
  const [customHeaders, setCustomHeaders] = useState(() => initialCustomHeaders(config));
  // Auth-server config
  const [authServerUrl, setAuthServerUrl] = useState(config.authServerUrl || '');
  const [authServerAdminToken, setAuthServerAdminToken] = useState(config.authServerAdminToken || '');
  const [authServerPublicUrl, setAuthServerPublicUrl] = useState(config.authServerPublicUrl || '');
  const [authServerPrivateUrl, setAuthServerPrivateUrl] = useState(config.authServerPrivateUrl || '');
  const [tenantSecret, setTenantSecret] = useState(config.tenantSecret || '');
  const [walletWebhook, setWalletWebhook] = useState(
    config.webhookUrl || config.walletWebhook || (typeof window !== 'undefined' ? `${window.location.origin}/api/webhook` : 'http://localhost:5000/api/webhook')
  );
  const [savingConfig, setSavingConfig] = useState(false);
  const [configMessage, setConfigMessage] = useState(null);

  // Tenant creation state
  const [walletName, setWalletName] = useState(`tenant_${Math.floor(Math.random() * 10000)}`);
  const [walletKey, setWalletKey] = useState(`secret_${Math.floor(Math.random() * 100000)}`);
  const [walletLabel, setWalletLabel] = useState('My OID4VCI Tenant');
  const [walletType, setWalletType] = useState('askar');
  const [creatingTenant, setCreatingTenant] = useState(false);
  const [tenantResult, setTenantResult] = useState(null);
  const [copiedToken, setCopiedToken] = useState(false);

  const sanitizedHeaders = () =>
    customHeaders
      .map((h) => ({ name: (h.name || '').trim(), value: h.value || '' }))
      .filter((h) => h.name !== '');

  const updateHeader = (index, field, value) => {
    setCustomHeaders((prev) => prev.map((h, i) => (i === index ? { ...h, [field]: value } : h)));
  };

  const addHeader = () => {
    setCustomHeaders((prev) => [...prev, { name: '', value: '' }]);
  };

  const removeHeader = (index) => {
    setCustomHeaders((prev) => prev.filter((_, i) => i !== index));
  };

  const handleSaveConfig = async (e) => {
    e.preventDefault();
    setSavingConfig(true);
    setConfigMessage(null);
    try {
      await axios.post('/api/config', {
        acapyUrl,
        bearerToken,
        customHeaders: sanitizedHeaders(),
        webhookUrl: walletWebhook,
        authServerUrl,
        authServerAdminToken,
        authServerPublicUrl,
        authServerPrivateUrl,
        tenantSecret,
      });
      setConfigMessage({ type: 'success', text: 'Configuration saved successfully!' });
      fetchConfig();
    } catch (err) {
      setConfigMessage({ type: 'error', text: err.response?.data?.error || err.message });
    } finally {
      setSavingConfig(false);
    }
  };

  const handleCreateTenant = async (e) => {
    e.preventDefault();
    setCreatingTenant(true);
    setTenantResult(null);
    try {
      const res = await axios.post('/api/multitenancy/create-tenant', {
        wallet_name: walletName,
        wallet_key: walletKey,
        label: walletLabel,
        wallet_type: walletType,
        acapyUrl: acapyUrl,
        customHeaders: sanitizedHeaders(),
        wallet_webhook: walletWebhook,
        // Pass auth-server params so backend can run the full setup sequence
        authServerUrl,
        authServerAdminToken,
        authServerPublicUrl,
        authServerPrivateUrl,
        tenantSecret,
      });
      setTenantResult(res.data);
      if (res.data.token) {
        setBearerToken(res.data.token);
      }
      fetchConfig();
    } catch (err) {
      setTenantResult({ error: err.response?.data?.error || err.message, logs: err.response?.data?.logs });
    } finally {
      setCreatingTenant(false);
    }
  };

  const copyToClipboard = (text) => {
    navigator.clipboard.writeText(text);
    setCopiedToken(true);
    setTimeout(() => setCopiedToken(false), 2000);
  };

  const AUTH_STEP_META = {
    tenantError: { step: 3, label: 'Auth-server tenant creation' },
    keyError: { step: 4, label: 'Signing key creation' },
    clientError: { step: 5, label: 'OAuth client creation' },
    issuerConfigError: { step: 6, label: 'Issuer configuration' },
    didError: { step: 7, label: 'Signing DID creation' },
    mdocSigningKeyError: { step: 8, label: 'mDOC signing key import' },
    mdocTrustAnchorError: { step: 9, label: 'mDOC trust anchor registration' },
  };

  const tenantStepErrors = tenantResult?.authStepResults
    ? Object.entries(tenantResult.authStepResults)
        .filter(([key, value]) => key.endsWith('Error') && value)
        .map(([key, value]) => {
          const meta = AUTH_STEP_META[key] || { step: null, label: key };
          return { key, step: meta.step, label: meta.label, error: value };
        })
        .sort((a, b) => (a.step ?? 99) - (b.step ?? 99))
    : [];
  const tenantFailed = Boolean(tenantResult?.error) || tenantStepErrors.length > 0;
  const fatalStepFromLogs = (() => {
    if (!tenantResult?.error || !Array.isArray(tenantResult.logs)) return null;
    for (const entry of tenantResult.logs) {
      const match = String(entry).match(/Fatal error step\s+(\d+)/i) || String(entry).match(/\bStep\s+(\d+)\b/i);
      if (match) return Number(match[1]);
    }
    return null;
  })();
  const failedStepSummary = [
    ...tenantStepErrors.map((e) => (e.step != null ? `Step ${e.step}` : e.label)),
    ...(fatalStepFromLogs != null && tenantStepErrors.length === 0 ? [`Step ${fatalStepFromLogs}`] : []),
  ].join(', ');

  return (
    <div className="tab-content">
      {/* ACA-Py Server & Auth Config */}
      <div className="card">
        <div className="card-title">
          <Server className="w-5 h-5 text-blue-400" />
          <span>ACA-Py Endpoint &amp; Auth Configuration</span>
        </div>
        <p className="card-subtitle">
          Configure the target ACA-Py server URL and Bearer token for OID4VCI plugin operations.
        </p>

        {configMessage && (
          <div className={`banner ${configMessage.type === 'success' ? 'banner-success' : 'banner-error'}`}>
            {configMessage.type === 'success' ? <CheckCircle className="w-5 h-5" /> : <ShieldAlert className="w-5 h-5" />}
            <span>{configMessage.text}</span>
          </div>
        )}

        <form onSubmit={handleSaveConfig}>
          <div className="form-grid">
            <div className="form-group">
              <label>ACA-Py Base URL</label>
              <input
                type="url"
                value={acapyUrl}
                onChange={(e) => setAcapyUrl(e.target.value)}
                placeholder="http://issuer:3001"
                required
              />
              <span className="label-hint">Base URL of your ACA-Py instance</span>
            </div>

            <div className="form-group full-width">
              <label>Bearer Token (JWT / Subwallet Auth Token)</label>
              <input
                type="text"
                value={bearerToken}
                onChange={(e) => setBearerToken(e.target.value)}
                placeholder="eyJhbGciOi..."
              />
              <span className="label-hint">Used in Authorization header for tenant endpoints. You can also generate one below.</span>
            </div>

            <div className="form-group full-width">
              <label>
                Request Headers
                <span className="label-hint">Optional — applied to ACA-Py requests</span>
              </label>
              {customHeaders.length === 0 && (
                <span className="label-hint">No custom headers. Add one below (e.g. apikey).</span>
              )}
              <div className="header-rows">
                {customHeaders.map((header, index) => (
                  <div className="header-row" key={index}>
                    <input
                      type="text"
                      value={header.name}
                      onChange={(e) => updateHeader(index, 'name', e.target.value)}
                      placeholder="Header name"
                      aria-label={`Header name ${index + 1}`}
                    />
                    <input
                      type="text"
                      value={header.value}
                      onChange={(e) => updateHeader(index, 'value', e.target.value)}
                      placeholder="Header value"
                      aria-label={`Header value ${index + 1}`}
                    />
                    <button
                      type="button"
                      className="btn btn-secondary btn-sm"
                      onClick={() => removeHeader(index)}
                      aria-label={`Remove header ${index + 1}`}
                    >
                      Remove
                    </button>
                  </div>
                ))}
              </div>
              <button type="button" className="btn btn-secondary btn-sm" onClick={addHeader} style={{ alignSelf: 'flex-start' }}>
                Add a new header
              </button>
            </div>
          </div>

          {/* Auth-server sub-section */}
          <div style={{ marginTop: '20px', paddingTop: '16px', borderTop: '1px solid #1e293b' }}>
            <p style={{ fontWeight: 600, marginBottom: '12px', color: '#94a3b8', fontSize: '0.85rem', textTransform: 'uppercase', letterSpacing: '0.05em' }}>
              Auth-Server Configuration{' '}
              <span className="label-hint" style={{ textTransform: 'none' }}>Optional — used during tenant creation</span>
            </p>
            <div className="form-grid">
              <div className="form-group full-width">
                <label>
                  Auth-Server Internal URL
                  <span className="label-hint">AUTH_SERVER_URL</span>
                </label>
                <input
                  type="text"
                  value={authServerUrl}
                  onChange={(e) => setAuthServerUrl(e.target.value)}
                  placeholder="http://auth-server:9000"
                />
                <span className="label-hint">Admin API base URL (e.g. port 9000)</span>
              </div>

              <div className="form-group full-width">
                <label>
                  Auth-Server Admin Token
                  <span className="label-hint">AUTH_SERVER_ADMIN_TOKEN</span>
                </label>
                <input
                  type="password"
                  value={authServerAdminToken}
                  onChange={(e) => setAuthServerAdminToken(e.target.value)}
                  placeholder="ADMIN_MANAGE_AUTH_TOKEN"
                />
                <span className="label-hint">Bearer token for auth-server admin API</span>
              </div>

              <div className="form-group full-width">
                <label>
                  Auth-Server Public URL
                  <span className="label-hint">AUTH_SERVER_PUBLIC_URL</span>
                </label>
                <input
                  type="text"
                  value={authServerPublicUrl}
                  onChange={(e) => setAuthServerPublicUrl(e.target.value)}
                  placeholder="https://your-ngrok-url.io"
                />
                <span className="label-hint">Public base URL reachable by wallets (ngrok / reverse proxy)</span>
              </div>

              <div className="form-group full-width">
                <label>
                  Auth-Server Private URL
                  <span className="label-hint">AUTH_SERVER_PRIVATE_URL</span>
                </label>
                <input
                  type="text"
                  value={authServerPrivateUrl}
                  onChange={(e) => setAuthServerPrivateUrl(e.target.value)}
                  placeholder="http://auth-server:9001"
                />
                <span className="label-hint">Private base URL used by ACA-Py internally (e.g. port 9001)</span>
              </div>

              <div className="form-group full-width">
                <label>
                  Tenant Secret (client_secret)
                  <span className="label-hint">TENANT_SECRET</span>
                </label>
                <input
                  type="password"
                  value={tenantSecret}
                  onChange={(e) => setTenantSecret(e.target.value)}
                  placeholder="TENANT_SECRET"
                />
                <span className="label-hint">Shared secret for the OAuth client created on the auth-server</span>
              </div>
            </div>
          </div>

          <button type="submit" className="btn btn-primary" disabled={savingConfig}>
            {savingConfig ? 'Saving...' : 'Save Configuration'}
          </button>
        </form>
      </div>

      {/* Multitenancy Tenant Creation */}
      <div className="card">
        <div className="card-title">
          <UserPlus className="w-5 h-5 text-purple-400" />
          <span>Create Tenant &amp; Obtain Bearer Token</span>
        </div>
        <p className="card-subtitle">
          Provisions a new ACA-Py subwallet and retrieves its Bearer Token. Configures auth-server,
          signing DID (JWK), imports mDOC signing key, and registers mDOC trust anchor.
        </p>

        <form onSubmit={handleCreateTenant}>
          <div className="form-grid">
            <div className="form-group">
              <label>Wallet / Tenant Name</label>
              <input
                type="text"
                value={walletName}
                onChange={(e) => setWalletName(e.target.value)}
                required
              />
            </div>

            <div className="form-group">
              <label>Wallet Secret Key</label>
              <input
                type="text"
                value={walletKey}
                onChange={(e) => setWalletKey(e.target.value)}
                required
              />
            </div>

            <div className="form-group">
              <label>Display Label</label>
              <input
                type="text"
                value={walletLabel}
                onChange={(e) => setWalletLabel(e.target.value)}
                required
              />
            </div>

            <div className="form-group">
              <label>Webhook URL</label>
              <input
                type="text"
                value={walletWebhook}
                onChange={(e) => setWalletWebhook(e.target.value)}
                placeholder="http://localhost:5000/api/webhook"
              />
              <span className="label-hint">Webhook URL dispatched to ACA-Py during tenant creation for issuance &amp; presentation events</span>
            </div>

            <div className="form-group">
              <label>Wallet Type</label>
              <select value={walletType} onChange={(e) => setWalletType(e.target.value)}>
                <option value="askar">askar</option>
                <option value="askar-anoncreds">askar-anoncreds</option>
                <option value="kanon-anoncreds">kanon-anoncreds</option>
              </select>
            </div>
          </div>

          <button type="submit" className="btn btn-primary" disabled={creatingTenant}>
            <Sparkles className="w-4 h-4" />
            {creatingTenant ? 'Creating Tenant...' : 'Create Tenant & Provision Token'}
          </button>
        </form>

        {tenantResult && (
          <div className="attributes-section" style={{ marginTop: '24px' }}>
            <div
              className={`banner ${tenantFailed ? 'banner-error' : 'banner-success'}`}
              style={{ flexDirection: 'column', alignItems: 'flex-start', gap: '12px' }}
            >
              <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
                {tenantFailed ? (
                  <ShieldAlert className="w-5 h-5" />
                ) : (
                  <CheckCircle className="w-5 h-5 text-emerald-400" />
                )}
                <strong style={{ fontSize: '1rem' }}>
                  {tenantFailed
                    ? failedStepSummary
                      ? `Tenant Creation Failed (${failedStepSummary})`
                      : 'Tenant Creation Failed'
                    : 'Tenant Provisioned Successfully!'}
                </strong>
              </div>

              {tenantResult.error && (
                <pre style={{ width: '100%', margin: 0 }}>
                  {`${fatalStepFromLogs != null ? `Step ${fatalStepFromLogs}: ` : ''}${typeof tenantResult.error === 'string' ? tenantResult.error : JSON.stringify(tenantResult.error, null, 2)}`}
                </pre>
              )}

              {tenantStepErrors.length > 0 && (
                <div style={{ width: '100%', display: 'flex', flexDirection: 'column', gap: '8px' }}>
                  {tenantStepErrors.map((item) => (
                    <pre key={item.key} style={{ width: '100%', margin: 0 }}>
                      {`Step ${item.step ?? '?'}: ${item.label}\n${typeof item.error === 'string' ? item.error : JSON.stringify(item.error, null, 2)}`}
                    </pre>
                  ))}
                </div>
              )}

              {(tenantResult.wallet_id || tenantResult.token) && (
                <div style={{ width: '100%' }}>
                  {tenantResult.wallet_id && (
                    <p style={{ fontSize: '0.85rem', marginBottom: '6px', color: '#94a3b8' }}>
                      <strong>Wallet ID:</strong> {tenantResult.wallet_id}
                    </p>
                  )}
                  {tenantResult.authStepResults?.mdocSigningKey?.id && (
                    <p style={{ fontSize: '0.85rem', marginBottom: '6px', color: '#38bdf8' }}>
                      <strong>mDOC Signing Key ID:</strong> {tenantResult.authStepResults.mdocSigningKey.id}
                    </p>
                  )}
                  {tenantResult.token && (
                    <>
                      <label style={{ marginBottom: '6px', color: '#f8fafc' }}>
                        Generated Bearer Token:
                      </label>
                      <div className="input-with-button">
                        <input type="text" readOnly value={tenantResult.token} style={{ background: '#090d16', color: '#38bdf8' }} />
                        <button
                          type="button"
                          className="btn btn-secondary btn-sm"
                          onClick={() => copyToClipboard(tenantResult.token)}
                        >
                          {copiedToken ? <CheckCircle className="w-4 h-4 text-emerald-400" /> : <Copy className="w-4 h-4" />}
                          {copiedToken ? 'Copied!' : 'Copy Token'}
                        </button>
                      </div>
                    </>
                  )}
                </div>
              )}

              {tenantResult.logs && tenantResult.logs.length > 0 && (
                <div style={{ width: '100%' }}>
                  <div style={{ display: 'flex', alignItems: 'center', gap: '6px', marginBottom: '8px', color: '#94a3b8' }}>
                    <Terminal className="w-4 h-4" />
                    <span style={{ fontSize: '0.82rem', fontWeight: 600 }}>Setup Log</span>
                  </div>
                  <pre style={{ background: '#090d16', border: '1px solid #1e293b', borderRadius: '6px', padding: '12px', fontSize: '0.78rem', color: '#94a3b8', overflowX: 'auto', maxHeight: '260px', overflowY: 'auto' }}>
                    {tenantResult.logs.join('\n')}
                  </pre>
                </div>
              )}
            </div>
          </div>
        )}
      </div>

      {/* Active Tenant Summary */}
      {config.activeTenant && (
        <div className="card">
          <div className="card-title">
            <Key className="w-5 h-5 text-emerald-400" />
            <span>Active Tenant Session</span>
          </div>
          <div className="form-grid">
            <div>
              <span className="label-hint">Wallet Name:</span>
              <p style={{ fontWeight: 600 }}>{config.activeTenant.wallet_name}</p>
            </div>
            <div>
              <span className="label-hint">Wallet ID:</span>
              <p style={{ fontFamily: 'monospace', fontSize: '0.85rem' }}>{config.activeTenant.wallet_id}</p>
            </div>
            <div>
              <span className="label-hint">Provisioned At:</span>
              <p>{new Date(config.activeTenant.created_at).toLocaleString()}</p>
            </div>
            <div>
              <span className="label-hint">Webhook URL:</span>
              <p style={{ fontFamily: 'monospace', fontSize: '0.85rem' }}>
                {config.activeTenant.webhook_url || walletWebhook || 'Not configured'}
              </p>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
