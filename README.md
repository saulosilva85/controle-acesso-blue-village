# Blue Village Residence - Controle de Acesso

Cadastro e controle de acesso de moradores e veículos. O sistema roda como serviço do Windows,
abre em janela própria no servidor e na portaria (ou pelo navegador) e guarda os dados em um banco PostgreSQL.

Versão atual: **1.17.0**

> **Situação:** os testes automáticos usam aparelhos simulados. O sistema ainda não foi validado em um
> Windows real nem nas faciais e antenas do condomínio. Siga o [roteiro de testes](#roteiro-de-testes)
> e use em paralelo com o controle atual antes de depender dele.

## Funcionalidades

- **Portaria:** totais do dia, últimas leituras das antenas e tags lidas sem cadastro.
- **Moradores:** cadastro com foto facial (webcam ou arquivo), consentimento LGPD e bloqueio por local.
- **Veículos:** placa, modelo, cor e tag, vinculados a um morador.
- **Histórico de acessos:** leituras das antenas, com filtro por data (até 500 registros).
- **Funcionários:** usuários do sistema e seus perfis.
- **Equipamentos:** leitores faciais, antenas, endereços de rede e integração.
- **Backup:** baixar e restaurar.

## Requisitos

- Windows 64 bits no servidor.
- PostgreSQL 14 ou superior instalado no servidor.
- Servidor, faciais e antenas na mesma rede interna, de preferência com IP fixo.
- Microsoft Edge WebView2 Runtime em cada computador com o aplicativo (já vem no Windows 11 e na maioria dos Windows 10). Se faltar, o
  instalador baixa e instala automaticamente, o que exige internet nesse momento.

## Instalação

1. Instale o PostgreSQL (https://www.postgresql.org/download/windows/) e anote a senha do usuário `postgres`.
2. Execute `BlueVillage-Setup.exe` como administrador.
3. No próprio servidor, abra o atalho **Blue Village - Controle de acesso** e
   informe os dados do PostgreSQL. O banco é criado automaticamente.
4. Entre com o usuário `admin` e a senha `blue@blue` e **troque a senha**.

A senha padrão só é aceita no próprio servidor. Pela rede, o acesso com ela é recusado.

### Atualização

1. Baixe um backup no menu **Backup**.
2. Execute o instalador novo por cima da versão atual.

O banco de dados e a configuração são mantidos.

### Desinstalação

Use "Aplicativos instalados" do Windows. O banco de dados, a configuração e os arquivos em
`C:\ProgramData\BlueVillage` são preservados.

## Uso em um computador ou em rede

**Um computador só:** instale nele e abra o atalho. Fechar a janela não para o sistema: o serviço
continua atendendo as antenas e os leitores. O endereço http://localhost:8080 também funciona no navegador.

**Servidor separado:** o computador da portaria (cliente) recebe só o aplicativo, sem PostgreSQL.

No **servidor**: instale como acima, defina um IP fixo e deixe a rede do Windows como Privada ou Domínio.

No **computador da portaria**:

1. Execute o mesmo `BlueVillage-Setup.exe` e escolha **Computador da portaria**.
2. Abra o sistema e informe o IP do servidor.
3. Compare o código mostrado com o do servidor (menu **Equipamentos**), confirme e responda **Sim** ao
   Windows para instalar o certificado. Isso é feito uma única vez por usuário do Windows.

Para mudar o IP depois: menu Iniciar > Blue Village > **Configurar servidor**. O endereço também é
pedido automaticamente quando o servidor não responde. O computador da portaria não acessa o banco de
dados diretamente: ele fala apenas com o servidor.

**Pelo navegador** (opcional, em qualquer computador da rede): baixe o certificado em
`http://IP-DO-SERVIDOR:8080/certificado`, instale em **Autoridades de Certificação Raiz Confiáveis**
e acesse `https://IP-DO-SERVIDOR:8443`.

Acesse pelo IP ou pelo nome do computador servidor. Outros nomes são recusados.

### Migração para um servidor novo

1. No computador atual, baixe um backup.
2. Instale o PostgreSQL e o sistema no servidor novo e restaure o backup.
3. Digite novamente as senhas em cada equipamento.
4. No computador antigo, execute o instalador e escolha **Computador da portaria** (ou desinstale),
   para não haver dois servidores ativos. Informe nele o IP do servidor novo.

## Perfis

| Ação | Porteiro | Supervisor | Administrador |
|---|:---:|:---:|:---:|
| Portaria e histórico de acessos | sim | sim | sim |
| Cadastrar e editar moradores | sim | sim | sim |
| Cadastrar, editar e excluir veículos | sim | sim | sim |
| Excluir moradores | não | sim | sim |
| Cadastrar e editar porteiros | não | sim | sim |
| Cadastrar supervisores e administradores | não | não | sim |
| Excluir funcionários | não | não | sim |
| Equipamentos e backup | não | não | sim |

O usuário `admin` não pode ser excluído, e ninguém exclui o próprio usuário.

## Equipamentos

### Leitores faciais

| Equipamento | Integração |
|---|---|
| Hikvision (ex.: DS-K1T672MWF) | envio automático (ISAPI, biblioteca de faces 1, porta 1) |
| Intelbras (linha Bio-T) | envio automático (API CGI) |
| Control iD | envio automático (Access API, grupo de acesso 1) |
| Outros | exportação de fotos e planilha CSV, ou novo driver em `facial.go` |

Cadastre cada leitor com nome, IP, usuário e senha do aparelho, use **Testar** e depois
**Sincronizar moradores**. As passagens registradas pelos leitores faciais ainda **não** são
importadas para o histórico.

### Antenas de tag veicular

- **Control iD iDUHF / iDUHF Lite** (a antena abre o portão sozinha): cadastre com IP, usuário e senha.
  O sistema grava os veículos liberados, retira os bloqueados e importa as leituras para o histórico.
- **Antena genérica TCP** que envia o número da tag em texto, uma por linha: cadastre como `IP:porta`.
  O sistema apenas registra a leitura; não aciona o portão.
- **Controladora ou outro software:** `POST /api/integracao/acesso` com o token mostrado em Equipamentos.
- **Antena ligada por Wiegand a uma controladora:** não há integração. É preciso desenvolvê-la para o modelo.

**Se a antena Control iD não reconhecer um carro:** aproxime o veículo, abra o cadastro dele e, no campo
"Leitura feita pela antena", escolha a leitura que apareceu. Ao trocar o número da tag, faça a leitura de novo.

Zeros à esquerda e separadores do número da tag são ignorados.

### Como o acesso é atualizado

- **Bloquear em um local:** no cadastro do morador, desmarque o leitor (ex.: Academia).
- **Bloquear tudo:** desmarque "Cadastro ativo". Vale para as faciais e para os veículos dele.
- **Aparelho sem comunicação:** a alteração fica pendente e é reenviada a cada minuto.
- **Aparelho desativado no sistema:** é atualizado quando for reativado.
- **Exclusão:** só é concluída depois que o acesso é retirado dos aparelhos.
- **Leitor novo:** nasce liberado para todos. Faça os bloqueios antes de sincronizar.
- **Excluir um equipamento** não apaga o que está gravado nele. Desative os cadastros antes.

Pessoas e tags cadastradas diretamente no aparelho, fora do sistema, não são removidas por aqui.

## Backup

- O backup é **manual**, em **Backup > Baixar backup agora**, escolhendo a pasta onde salvar. Faça com frequência e guarde fora do servidor.
- O arquivo `.zip` inclui moradores com fotos, veículos, funcionários, equipamentos, bloqueios e histórico.
- **Não inclui** a configuração do banco, a chave de criptografia nem o certificado.
- Antes de cada restauração o sistema guarda uma cópia do estado atual em
  `C:\ProgramData\BlueVillage\backups`.
- A restauração substitui todos os dados. Se aparecer um aviso sobre algum aparelho, apague nele o
  cadastro indicado.
- O arquivo contém dados pessoais e biométricos: guarde em local de acesso restrito.

## Segurança

- Senhas de login guardadas como hash bcrypt (não é possível recuperá-las).
- Senhas do PostgreSQL e dos equipamentos criptografadas com AES-256-GCM. A chave (`secret.key`) é
  protegida pela DPAPI do Windows e vale só naquele computador.
- Na rede, a interface usa HTTPS (porta 8443).
- Bloqueio de 5 minutos após 10 tentativas de login sem sucesso.
- A integração de equipamentos (`/api/integracao/`) também aceita HTTP.
- Use somente na rede interna. **Nunca exponha o sistema à internet.**
- Fotos faciais são dados sensíveis (LGPD): colete o consentimento e restrinja o acesso.

## Solução de problemas

Configuração, log (`sistema.log`) e cópias de segurança ficam em `C:\ProgramData\BlueVillage`.

| Problema | O que verificar |
|---|---|
| Aviso sobre o WebView2 | Conectar à internet e executar o instalador de novo |
| A janela ou a página não abre | Serviço "Blue Village - Controle de Acesso" iniciado em `services.msc` |
| "Sem conexão com o banco de dados" | Serviço do PostgreSQL iniciado |
| Outro computador não acessa | IP do servidor, rede Privada ou Domínio, portas 8080 e 8443 |
| Aviso de certificado na portaria | **Configurar servidor** e conectar novamente |
| Webcam não funciona no cliente | Acessar por `https://` com o certificado instalado |
| Falha em facial ou antena | **Testar** em Equipamentos; conferir IP, usuário e senha |

## Roteiro de testes

1. O atalho aparece e o sistema volta sozinho depois de reiniciar o computador.
2. **Testar** funciona em cada facial e antena.
3. Um morador com foto é reconhecido nas faciais liberadas.
4. Bloqueado na academia, ele não entra lá, mas entra nas demais.
5. A tag do carro abre o portão e a leitura aparece no histórico.
6. Depois de desativar o carro e a pessoa, ambos **não** têm mais acesso.
7. Bloqueie alguém com a facial desligada, religue e confirme que o bloqueio chegou.
8. O cliente acessa o servidor pela rede (se houver).
9. Um backup é baixado e restaurado com os dados corretos.

## Desenvolvimento

Go (versão indicada em `go.mod`), PostgreSQL e NSIS.

    BV_TEST_PG="localhost 5432 postgres SENHA" go test ./...
    ./build.sh      # gera dist/BlueVillage-Setup.exe

A variável `BV_DATA` troca a pasta de dados. O GitHub Actions testa e gera o instalador a cada envio
para `main` (aba Actions > Artifacts). Uma tag `v*` publica o instalador em Releases.
