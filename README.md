# Blue Village Residence - Controle de Acesso

Sistema de cadastro e controle de acesso de moradores e veículos. Servidor Windows (serviço),
interface pelo navegador e banco de dados PostgreSQL.

## Instalação no servidor Windows (64 bits)

1. Instale o PostgreSQL 14 ou superior (https://www.postgresql.org/download/windows/) e anote a senha do usuário `postgres`.
2. Execute `BlueVillage-Setup.exe` como administrador.
3. No próprio servidor, abra http://localhost:8080 e informe os dados do PostgreSQL (o banco é criado automaticamente).
4. Entre com usuário `admin` e senha `blue@blue` e **troque a senha**.

Outros computadores da rede acessam `http://IP-DO-SERVIDOR:8080` (a rede do Windows deve estar como Privada ou Domínio).
Configuração, log e backups ficam em `C:\ProgramData\BlueVillage`.

## Perfis

| Perfil | Permissões |
|---|---|
| Porteiro | Portaria, moradores, veículos, histórico |
| Supervisor | + cadastra porteiros, exclui moradores, testa/sincroniza leitores, baixa backup |
| Administrador | + todos os funcionários (inclusive excluir), equipamentos, restauração de backup |

## Leitores faciais

| Equipamento | Integração |
|---|---|
| Intelbras (linha Bio-T) | envio automático (API CGI) |
| Control iD | envio automático (Access API, grupo de acesso 1) |
| Hikvision | envio automático (ISAPI, biblioteca de faces 1, porta 1) |
| Outros | exportação de fotos + planilha CSV, ou novo driver em `facial.go` |

**Os drivers foram testados apenas com um simulador. Valide no equipamento real.**
As passagens registradas pelos leitores faciais ainda não são importadas para o histórico.

## Antenas de tag veicular

- **Antena com TCP** que envia o número da tag como texto, uma por linha: cadastre em Equipamentos como `IP:porta`.
- **Controladora ou outro software**: `POST /api/integracao/acesso` com o token mostrado em Equipamentos.
- **Antena ligada por Wiegand a uma controladora**: o servidor não recebe a leitura e o cadastro feito aqui
  não é gravado na controladora. É preciso uma integração específica para o modelo.

Este sistema informa se a tag está liberada e registra o evento; ele não aciona o portão.
Zeros à esquerda e separadores do número da tag são ignorados.

## Backup

- Menu **Backup**: baixar e restaurar (`.zip` com dados e fotos).
- Automático: um por dia, mantendo os 30 últimos, em `C:\ProgramData\BlueVillage\backups`.
  Copie para outro local; o arquivo contém dados pessoais e senhas de equipamentos.

## Segurança

- Senhas de login: hash bcrypt (não é possível recuperar).
- Senhas do PostgreSQL (`config.json`) e dos leitores faciais (banco e backups): AES-256-GCM.
  A chave fica em `secret.key`, protegida pela DPAPI do Windows e válida só neste computador.
  Ao restaurar um backup em **outro servidor**, digite novamente as senhas dos leitores.

A comunicação é HTTP: use somente na rede interna, nunca exposta à internet.
Fotos faciais são dados biométricos (LGPD): colete consentimento e restrinja o acesso.

## Desenvolvimento

    BV_TEST_PG="localhost 5432 postgres SENHA" go test ./...
    ./build.sh      # requer Go e NSIS; gera dist/BlueVillage-Setup.exe

O GitHub Actions gera o instalador a cada envio para `main` (aba Actions > Artifacts).
Uma tag `v1.0.0` publica o instalador em Releases.
