import { create } from '@bufbuild/protobuf'
import { type FormEvent, useState } from 'react'
import type { GetNetworkResponse } from '../gen/nodekeep/v1/network_pb'
import { CertificateSchema, type Settings } from '../gen/nodekeep/v1/settings_pb'
import { Button } from '../ui/action'
import { Choice, Fields, SelectField, TextField, Toggle } from '../ui/form'
import { when } from '../ui/format'
import { Columns, Facts, Section } from '../ui/parts'
import { usePropose } from '../ui/propose'
import { saveFile } from '../ui/save-file'
import { RoutingFrame } from './routing'

const methods = [
  { value: 'dns', title: 'Let’s Encrypt, over your DNS provider', text: 'One certificate for all names below the domain. Nothing has to be reachable from the internet.' },
  { value: 'https', title: 'Let’s Encrypt, over HTTPS', text: 'A certificate for each address. All of them have to be reachable from the internet on port 443.' },
  { value: 'own', title: 'From this node', text: 'Works without the internet and with any domain. Each device has to trust this node once.' },
]

export function DomainPage() {
  return <RoutingFrame>{(network) => network.settings && <DomainForm network={network} settings={network.settings} />}</RoutingFrame>
}

function DomainForm({ network, settings }: { network: GetNetworkResponse; settings: Settings }) {
  const [domain, setDomain] = useState(settings.domain)
  const [certificate, setCertificate] = useState({ method: settings.certificate?.method ?? '', email: settings.certificate?.email ?? '', provider: settings.certificate?.provider || 'cloudflare' })
  const [token, setToken] = useState('')
  const [internet, setInternet] = useState(settings.internet)
  const [record, setRecord] = useState(settings.publicRecord)
  const propose = usePropose()
  const overDns = certificate.method === 'dns'
  const overCloudflare = overDns && certificate.provider === 'cloudflare'
  // There is no token yet for a provider that the node does not use.
  const hasToken = settings.certificate?.method === 'dns' && settings.certificate.provider === certificate.provider
  const save = (event: FormEvent) => {
    event.preventDefault()
    const provider = overDns ? certificate.provider : ''
    propose.mutate({ case: 'changeSettings', value: { settings: { ...settings, domain, certificate: create(CertificateSchema, { ...certificate, provider }), internet, publicRecord: record && overCloudflare }, dnsToken: overDns ? token : '' } })
  }
  return (
    <Columns side={<Outside network={network} settings={settings} />}>
      <form onSubmit={save} className="flex flex-col gap-6">
        <Section title="Domain">
          <Fields>
            <TextField title="Domain" value={domain} onChange={setDomain} required hint={`Nodekeep is at nodekeep.${settings.domain}`} />
          </Fields>
          <div className="card">
            <Toggle title="Open Nodekeep from the internet" text="Otherwise only from your home network. An app has its own setting." checked={internet} onChange={setInternet} />
          </div>
        </Section>
        <Section title="Certificate">
          <Choice label="Certificate" options={methods} value={certificate.method} onChange={(method) => setCertificate({ ...certificate, method })} />
          {certificate.method !== 'own' && (
            <Fields>
              <TextField title="Email address" value={certificate.email} onChange={(email) => setCertificate({ ...certificate, email })} required hint="For Let’s Encrypt" />
              {overDns && (
                <SelectField title="DNS provider" value={certificate.provider} onChange={(provider) => setCertificate({ ...certificate, provider })} options={network.dnsProviders.map(({ id, title }) => [id, title])} />
              )}
              {overDns && (
                <TextField
                  title="Token"
                  secret
                  value={token}
                  onChange={setToken}
                  required={!hasToken}
                  hint={`${hasToken ? 'Leave it empty to keep the one of today.' : 'OpenBao keeps it.'}${overCloudflare ? ' It needs the rights Zone, Zone, Read and Zone, DNS, Edit.' : ''}`}
                />
              )}
            </Fields>
          )}
          {overCloudflare && (
            <div className="card">
              <Toggle title={`Lead *.${domain} to your router`} text="Nodekeep makes this record at Cloudflare, and changes it whenever your router gets another address." checked={record} onChange={setRecord} />
            </div>
          )}
        </Section>
        <div className="flex gap-3">
          <Button word="Save" submit disabled={propose.isPending} />
        </div>
      </form>
    </Columns>
  )
}

/** What the internet and the devices at home have to know. */
function Outside({ network, settings }: { network: GetNetworkResponse; settings: Settings }) {
  const record = network.publicRecord
  const served = network.addresses.find(({ route }) => route?.host === `nodekeep.${settings.domain}`)?.certificate
  return (
    <>
      <Section title="From the internet">
        <Facts
          facts={[
            ['Your router', `has to forward port 443 (TCP) to ${settings.address}.`],
            [
              'DNS record',
              record
                ? `*.${settings.domain} leads to ${record.address || 'an unknown address'}, ${record.problem ? `but there is a problem: ${record.problem}` : record.checkTime ? `checked ${when(record.checkTime)}` : 'not checked yet'}`
                : `*.${settings.domain} needs an A record at your DNS provider, which leads to your router.`,
            ],
          ]}
        />
      </Section>
      <Section title="Certificate today">
        <Facts
          facts={[
            ['From', served?.issuer ?? 'There is none yet'],
            ['Ends', served?.endTime ? `${when(served.endTime)}, and Nodekeep renews it before` : ''],
          ]}
        />
      </Section>
      {network.authority && (
        <Section title="Authority of this node" actions={<Button word="Download" label="Download the authority of this node" onClick={() => saveFile('nodekeep.crt', network.authority)} />}>
          <p className="card text-muted px-4 py-3 font-sans">Only for certificates from this node. Install it on each device as a trusted authority.</p>
        </Section>
      )}
    </>
  )
}
