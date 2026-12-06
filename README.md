# Protótipos de coordenação assíncrona para o TCC

Material de reprodução do trabalho **Análise experimental da coordenação de serviços na migração de monólitos transacionais para apoiar decisões arquiteturais**.

O experimento compara três formas de coordenar um fluxo sintético de pagamento: orquestração, coreografia e abordagem híbrida. Todos os modelos executam as mesmas etapas de validação, análise de fraude e autorização. O que muda é quem decide a próxima etapa. A comunicação interna usa RabbitMQ/AMQP; o k6 usa HTTP apenas para iniciar a transação e consultar o resultado.

Esta cópia contém o código, a configuração e os scripts dos ensaios. Não contém resultados brutos, dados de clientes nem arquivos pessoais. O ambiente do ensaio original não registrou um identificador Git; um commit feito ao publicar este pacote identificará a cópia disponibilizada, não um commit histórico recuperado da coleta.

## 1. Preparar o ambiente

- Use Windows com Docker Desktop em modo de contêineres Linux e Docker Compose disponível no comando `docker compose`. Inicie o Docker Desktop antes dos testes.
- Use o PowerShell 7 ou o Windows PowerShell 5.1. Os comandos abaixo partem da pasta que contém `docker-compose.yml`.
- Deixe livres as portas HTTP 8080, 8081 e 8082 e não execute duas matrizes simultaneamente na mesma estação. Use apenas um ambiente local e uma rede confiável: os protótipos simulam pagamentos, não possuem autenticação HTTP e não devem ser expostos à internet. O broker usa credenciais fictícias de laboratório na rede interna do Compose.
- O código é compilado pelo Docker, portanto não é preciso instalar Go para executar a matriz. No primeiro uso, o Docker precisa baixar imagens e dependências.
- A coleta original usou Docker 29.6.1, Docker Compose 5.2.0 e k6 2.1.0 em contêiner. O script usa um `k6` local se o encontrar no `PATH`; para usar a mesma forma de execução do ensaio original, rode em um terminal sem k6 no `PATH`. Nesse caso, o script usa automaticamente `grafana/k6:2.1.0`, que acessa os serviços via `host.docker.internal`.

Antes de começar:

```powershell
docker version
docker compose version
```

## 2. Fazer um teste curto

Execute primeiro um cenário de 100 transações por segundo, com uma repetição em cada arquitetura. Esse teste serve para verificar o ambiente, não para comparar resultados com os do TCC.

```powershell
.\scripts\run-experiments.ps1 -Repetitions 1 -Scenarios 100 -Duration 30s -WarmupDuration 10s
```

No Prompt de Comando do Windows (CMD), o equivalente é:

```bat
powershell.exe -NoProfile -ExecutionPolicy Bypass -File ".\scripts\run-experiments.ps1" -Repetitions 1 -Scenarios 100 -Duration 30s -WarmupDuration 10s
```

## 3. Executar a matriz do TCC

No PowerShell:

```powershell
.\scripts\run-experiments.ps1
```

Ou no CMD:

```bat
powershell.exe -NoProfile -ExecutionPolicy Bypass -File ".\scripts\run-experiments.ps1"
```

O comando padrão executa **60 ensaios**: as três arquiteturas, em quatro cenários, com cinco repetições por combinação. A ordem das arquiteturas é sorteada dentro de cada cenário e repetição. Antes de cada ensaio, há um aquecimento nominal de 30 s a 100 transações/s. Os três cenários fixos oferecem 100, 500 e 1.000 transações/s durante 2 min cada. No ensaio de saturação, as cargas-alvo são 100, 500, 1.000, 1.500 e 2.000 transações/s, com 15 s de transição e 45 s de permanência por etapa, somando 5 min de carga programada. Reserve algumas horas para a matriz completa.

Cada arquitetura usa quatro contêineres de aplicação, limitados a 0,5 CPU e 256 MB por contêiner. Usa-se uma instância RabbitMQ 4.3.2, limitada a 1 CPU e 512 MB, recriada entre ensaios. A configuração usa 64 canais de publicação, até 64 processamentos em paralelo nos serviços consumidores e prefetch de 128 mensagens não confirmadas. As esperas simuladas são de 15 ms (validação), 20 ms (fraude) e 25 ms (autorização). A taxa de injeção de falhas de negócio é zero; isso não impede falhas técnicas ou timeouts sob carga.

Os limites de aprovação do k6 ficam desativados na coleta. Timeouts, descartes e perda de vazão são resultados esperados em sobrecarga e devem ser preservados na análise.

## 4. Localizar, retomar e consolidar os resultados

O script mostra ao final a pasta criada em `results/raw/AAAAMMDD-HHMMSS`. Ela contém os metadados da execução e uma subpasta para cada ensaio, com o resumo do k6, o console, os logs dos serviços e a situação das filas. Guarde essa saída localmente.

Se uma matriz completa for interrompida, informe a própria pasta daquela execução. Não retome a pasta do teste curto como se fosse a matriz completa. O script preserva ensaios que passaram pelas verificações de conclusão.

```powershell
.\scripts\run-experiments.ps1 -ResumeResultsRoot ".\results\raw\AAAAMMDD-HHMMSS"
```

Para gerar o `summary.csv`, substitua `AAAAMMDD-HHMMSS` pelo nome da pasta da execução:

```powershell
.\scripts\summarize-results.ps1 -ResultsRoot ".\results\raw\AAAAMMDD-HHMMSS"
```

```bat
powershell.exe -NoProfile -ExecutionPolicy Bypass -File ".\scripts\summarize-results.ps1" -ResultsRoot ".\results\raw\AAAAMMDD-HHMMSS"
```

O CSV tem uma linha por ensaio. Na matriz completa, confira se há 60 linhas de dados. Compare as medianas e os intervalos interquartis das cinco repetições de cada cenário e arquitetura. A taxa de sucesso descreve as iterações iniciadas; `dropped_iterations` registra demanda que o k6 não conseguiu iniciar. Para calcular a vazão de sucesso, divida `succeeded` pelo tempo observado do ensaio em segundos; `iterations_per_second` não é a mesma métrica. O p95 e o p99 terminais consideram transações com estado final observado pelo k6 e não incluem timeouts. A latência terminal medida pelo servidor pode ultrapassar o prazo de consulta do cliente, pois as duas medidas têm pontos de partida diferentes.

As taxas configuradas e os limites dos contêineres são reproduzíveis, mas os números de desempenho variam conforme a máquina, a versão do ambiente e as condições da execução. Este experimento não é uma avaliação de um sistema de pagamentos real.

## Arquivos da cópia

- `cmd/` e `internal/`: serviços, implementação compartilhada e testes Go.
- `Dockerfile` e `docker-compose.yml`: construção, dependências e perfis de execução.
- `scripts/k6_*.js` e `scripts/lib/`: cenários de carga e fluxo comum do k6.
- `scripts/run-experiments.ps1` e `scripts/summarize-results.ps1`: execução da matriz e consolidação dos resumos.
- `go.mod` e `go.sum`: dependências do projeto.

Ao compartilhar novos resultados, revise-os antes do envio. O CSV gerado pelo script inclui a coluna `source` com caminhos locais; remova-a de qualquer cópia pública. Não compartilhe logs brutos, credenciais nem arquivos de configuração pessoal.
