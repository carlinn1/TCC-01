export function renderErrorPage(): string {
  return `<!doctype html>
<html lang="pt-BR">
  <head>
    <meta charset="utf-8" />
    <title>Não foi possível carregar esta página</title>
    <meta name="viewport" content="width=device-width, initial-scale=1" />
  </head>
  <body>
    <main>
      <h1>Não foi possível carregar esta página</h1>
      <p>Ocorreu um erro interno ao processar a solicitação. Tente recarregar ou volte para a página inicial.</p>
      <p>
        <a href="">Tentar novamente</a>
        &middot;
        <a href="/">Voltar ao início</a>
      </p>
    </main>
  </body>
</html>`;
}
