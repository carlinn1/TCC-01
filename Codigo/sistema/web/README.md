# Gêmeo Digital Governado — Interface Web (`E11`)

Interface web mínima anti-viés em React + TanStack Start + Tailwind CSS para gestão tática de cronogramas (CPM, PERT-Beta, Monte Carlo, CRN e aprovação humana *fail-closed* Categoria 2).

## Execução Local com a API Go Real

1. **Subir o Core PM Service (Go):**
   ```bash
   cd Codigo/sistema
   go run ./cmd/core-pm
   # Escuta em http://localhost:8080 (CORS liberado para http://localhost:3000)
   ```

2. **Subir a Interface Web:**
   ```bash
   cd Codigo/sistema/web
   cp .env.example .env
   npm install
   npm run dev
   # Acesse http://localhost:3000
   ```
