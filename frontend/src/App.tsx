import Nav from "./components/Nav";
import Cache from "./pages/Cache";
import Synthesize from "./pages/Synthesize";

const pages: Record<string, () => React.JSX.Element> = {
  cache: Cache,
};

export default function App() {
  const name = location.pathname.replace(/^\/apps\/tts\/?/, "").split("/")[0];
  const Page = pages[name] ?? Synthesize;
  return (
    <div className="app">
      <div className="backdrop" aria-hidden="true" />
      <Nav current={name} />
      <Page />
    </div>
  );
}
