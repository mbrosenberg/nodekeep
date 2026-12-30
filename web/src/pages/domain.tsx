import { create } from '@bufbuild/protobuf'
import { type FormEvent, useState } from 'react'
import type { GetNetworkResponse } from '../gen/nodekeep/v1/network_pb'
import { CertificateSchema, type Settings } from '../gen/nodekeep/v1/settings_pb'
import { Button, ButtonLink } from '../ui/action'
import { Choice, Fields, SelectField, TextField, Toggle } from '../ui/form'
import { when } from '../ui/format'
import { Columns, Facts, Note, Section } from '../ui/parts'
import { usePropose } from '../ui/propose'
import { saveFile } from '../ui/save-file'
import { RoutingFrame } from './routing'

const methods = [
  { value: 'dns', title: 'Let’s Encrypt, over your DNS provider', text: 'One certificate for all names below the domain. Nothing has to be reachable from the internet.' },
  { value: 'https', title: 'Let’s Encrypt, over HTTPS', text: 'A certificate for each address. All of them have to be reachable from the internet on port 443.' },
  { value: 'own', title: 'From this node', text: 'Works without the internet and with any domain. Install the authority of this node on each device first.' },
]

export function DomainPage() {
  return <RoutingFrame>{(network) => network.settings && <DomainForm key={JSON.stringify(network.settings)} network={network} settings={network.settings} />}</RoutingFrame>
}

function DomainForm({ network, settings }: { network: GetNetworkResponse; settings: Settings }) {
  const [domain, setDomain] = useState(settings.domain)
  const [certificate, setCertificate] = useState({ method: settings.certificate?.method ?? '', email: settings.certificate?.email ?? '', provider: settings.certificate?.provider || (network.dnsProviders[0]?.id ?? '') })
  const [token, setToken] = useState('')
  const [internet, setInternet] = useState(settings.internet)
  const [record, setRecord] = useState(settings.publicRecord)
  const propose = usePropose()
  const overDns = certificate.method === 'dns'
  const keeper = overDns ? network.dnsProviders.find(({ id, keepsRecord }) => keepsRecord && id === certificate.provider) : undefined
  // There is no token yet for a provider that the node does not use.
  const hasToken = settings.certificate?.method === 'dns' && settings.certificate.provider === certificate.provider
  const save = (event: FormEvent) => {
    event.preventDefault()
    propose.mutate({ case: 'changeSettings', value: { settings: { ...settings, domain, certificate: create(CertificateSchema, certificate), internet, publicRecord: record && !!keeper }, dnsToken: token } })
  }
  return (
    <Columns side={<Outside network={network} settings={settings} />}>
      <form onSubmit={save} className="flex flex-col gap-6">
        <Section title="Domain">
          <Fields>
            <TextField title="Domain" value={domain} onChange={setDomain} required hint="The address of Nodekeep. Those of apps are below it." />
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
                <>
                  <SelectField title="DNS provider" value={certificate.provider} onChange={(provider) => setCertificate({ ...certificate, provider })} options={network.dnsProviders.map(({ id, title }) => [id, title])} />
                  <TextField
                    title="Token"
                    secret
                    value={token}
                    onChange={setToken}
                    required={!hasToken}
                    hint={`${hasToken ? 'Leave it empty to keep the one of today.' : 'OpenBao keeps it.'}${certificate.provider === 'cloudflare' ? ' It needs the rights Zone, Zone, Read and Zone, DNS, Edit.' : ''}`}
                  />
                </>
              )}
            </Fields>
          )}
          {keeper && (
            <div className="card">
              <Toggle title={`Lead ${internet ? `${domain} and ` : ''}*.${domain} to your router`} text={`Nodekeep makes the records at ${keeper.title}, and changes them whenever your router gets another address.`} checked={record} onChange={setRecord} />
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
  const names = [...(settings.internet || settings.certificate?.method === 'https' ? [settings.domain] : []), `*.${settings.domain}`]
  const served = network.addresses[0]?.certificate // The first address is that of Nodekeep itself.
  return (
    <>
      <Section title="From the internet">
        <Facts
          facts={[
            ['Your router', `has to forward port 443 (TCP) to ${settings.address}.`],
            [
              'DNS record',
              record
                ? `${record.names.join(' and ')} ${record.names.length > 1 ? 'lead' : 'leads'} to ${record.address || 'an unknown address'}, ${record.problem ? `but there is a problem: ${record.problem}` : record.checkTime ? `checked ${when(record.checkTime)}` : 'not checked yet'}`
                : `${names.join(' and ')} ${names.length > 1 ? 'need A records' : 'needs an A record'} at your DNS provider, with the public address of your router.`,
            ],
          ]}
        />
      </Section>
      <Section title="Certificate today">
        {served?.overdue && (
          <Note title="It should have been renewed already" action={<ButtonLink word="Open logs" to="/containers/$name/logs" params={{ name: 'traefik' }} />}>
            The log of Traefik says why that does not work.
          </Note>
        )}
        <Facts
          facts={[
            ['From', served?.issuer ?? 'There is none yet'],
            ['Ends', served?.endTime ? `${when(served.endTime)}${served.overdue ? '' : ', and Nodekeep renews it before'}` : ''],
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
