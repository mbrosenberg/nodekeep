import { LiveLog } from '../ui/live-log'
import { AppPage } from './app-page'

/** What the containers of an app write, as they do it. */
export const AppLogsPage = () => <AppPage tab="Logs">{({ app, workload }) => workload && <LiveLog name={app.name} from={{ containers: workload.containers.map(({ name }) => name) }} />}</AppPage>
