package cn.iyque.service.impl;

import cn.iyque.dao.IYQueComplaintAnnexDao;
import cn.iyque.dao.IYQueComplaintDao;
import cn.iyque.dao.IYqueMaterialDao;
import cn.iyque.entity.IYQueComplain;
import cn.iyque.entity.IYqueComplainAnnex;
import cn.iyque.entity.IYqueMaterial;
import cn.iyque.exception.IYqueException;
import cn.iyque.service.IYQueComplaintService;
import org.hibernate.SessionFactory;
import org.hibernate.cfg.AvailableSettings;
import org.hibernate.cfg.Configuration;
import org.hibernate.dialect.MySQL8Dialect;
import org.hibernate.tool.schema.Action;
import org.junit.jupiter.api.AfterAll;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.TestInstance;
import org.springframework.aop.framework.ProxyFactory;
import org.springframework.data.domain.PageRequest;
import org.springframework.data.jpa.repository.support.JpaRepositoryFactory;
import org.springframework.jdbc.datasource.DriverManagerDataSource;
import org.springframework.orm.jpa.JpaTransactionManager;
import org.springframework.orm.jpa.SharedEntityManagerCreator;
import org.springframework.test.util.ReflectionTestUtils;
import org.springframework.transaction.annotation.AnnotationTransactionAttributeSource;
import org.springframework.transaction.interceptor.TransactionInterceptor;
import org.springframework.transaction.support.TransactionTemplate;

import java.sql.SQLException;
import java.util.Date;
import java.util.List;
import java.util.concurrent.CyclicBarrier;
import java.util.concurrent.Executors;
import java.util.concurrent.TimeUnit;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

/**
 * 在一次性 MySQL 8 空库上显式运行 mvn -B -Dtest=ComplaintPersistenceIT test。
 * 不加载应用配置，不清理已有数据，测试结束后由调用方销毁临时实例。
 */
@TestInstance(TestInstance.Lifecycle.PER_CLASS)
class ComplaintPersistenceIT {
    private static final String DATABASE = "jdlg_crm_it";
    private static final String USER = "jdlg_crm_test";
    private SessionFactory sessions;
    private TransactionTemplate transaction;
    private IYQueComplaintDao complaints;
    private IYQueComplaintAnnexDao annexes;
    private IYQueComplaintService service;
    private IYqueMaterialDao materialDao;
    private final IYqueMaterialServiceImpl materials = new IYqueMaterialServiceImpl();

    private static DriverManagerDataSource emptyTestDatabase() throws SQLException {
        String port = System.getenv("JDLG_CRM_TEST_MYSQL_PORT");
        String password = System.getenv("JDLG_CRM_TEST_MYSQL_PASSWORD");
        if (port == null || port.isBlank() || password == null || password.isBlank()) {
            throw new IllegalStateException("请设置专用 MySQL 测试端口和密码");
        }
        int number = Integer.parseInt(port);
        if (number < 1 || number > 65535) {
            throw new IllegalStateException("测试端口无效");
        }
        String url = "jdbc:mysql://127.0.0.1:" + number + "/" + DATABASE
                + "?connectTimeout=5000&socketTimeout=15000";
        DriverManagerDataSource source = new DriverManagerDataSource(url, USER, password);
        try (var connection = source.getConnection(); var statement = connection.createStatement()) {
            try (var identity = statement.executeQuery("SELECT DATABASE(), SUBSTRING_INDEX(CURRENT_USER(), '@', 1)")) {
                if (!identity.next() || !DATABASE.equals(identity.getString(1)) || !USER.equals(identity.getString(2))) {
                    throw new IllegalStateException("仅允许使用专用 MySQL 测试库和测试账号");
                }
            }
            try (var modes = statement.executeQuery("SELECT @@SESSION.sql_mode")) {
                if (!modes.next() || (!modes.getString(1).contains("STRICT_TRANS_TABLES")
                        && !modes.getString(1).contains("STRICT_ALL_TABLES"))) {
                    throw new IllegalStateException("MySQL 必须启用严格模式");
                }
            }
            try (var tables = statement.executeQuery("SHOW FULL TABLES")) {
                if (tables.next()) {
                    throw new IllegalStateException("测试库已有表或视图，拒绝运行");
                }
            }
        }
        return source;
    }

    @BeforeAll
    void setup() throws SQLException {
        var source = emptyTestDatabase();
        var config = new Configuration().addAnnotatedClass(IYQueComplain.class)
                .addAnnotatedClass(IYqueComplainAnnex.class).addAnnotatedClass(IYqueMaterial.class);
        config.getProperties().put(AvailableSettings.DATASOURCE, source);
        config.setProperty(AvailableSettings.DIALECT, MySQL8Dialect.class.getName());
        config.setProperty(AvailableSettings.HBM2DDL_AUTO, Action.CREATE_ONLY.getExternalHbm2ddlName());
        config.setProperty(AvailableSettings.HBM2DDL_HALT_ON_ERROR, "true");
        sessions = config.buildSessionFactory();
        var manager = new JpaTransactionManager(sessions);
        transaction = new TransactionTemplate(manager);
        var factory = new JpaRepositoryFactory(SharedEntityManagerCreator.createSharedEntityManager(sessions));
        complaints = factory.getRepository(IYQueComplaintDao.class);
        annexes = factory.getRepository(IYQueComplaintAnnexDao.class);
        materialDao = factory.getRepository(IYqueMaterialDao.class);
        ReflectionTestUtils.setField(materials, "yqueMaterialDao", materialDao);

        var target = new IYQueComplaintServiceImpl();
        ReflectionTestUtils.setField(target, "iyQueComplaintDao", complaints);
        ReflectionTestUtils.setField(target, "iyQueComplaintAnnexDao", annexes);
        var proxy = new ProxyFactory(target);
        var advice = new TransactionInterceptor();
        advice.setTransactionManager(manager);
        advice.setTransactionAttributeSource(new AnnotationTransactionAttributeSource());
        proxy.addAdvice(advice);
        service = (IYQueComplaintService) proxy.getProxy();
    }

    @AfterAll
    void close() {
        if (sessions != null) {
            sessions.close();
        }
    }

    private Long addComplaint() {
        return transaction.execute(status -> complaints.saveAndFlush(IYQueComplain.builder()
                .complainUserContent("原投诉").complainUserPhone("原联系方式").complainType(102)
                .complainTime(new Date(1609459200000L)).handleState(1).build()).getId());
    }

    @Test
    void concurrentHandlingPreservesTheOriginalAndOnlyOneNewAttachment() throws Exception {
        Long id = addComplaint();
        Long otherId = addComplaint();
        var original = transaction.execute(status -> annexes.saveAndFlush(
                new IYqueComplainAnnex(null, id, 1, "original.jpg")));
        var other = transaction.execute(status -> annexes.saveAndFlush(
                new IYqueComplainAnnex(null, otherId, 2, "other.jpg")));
        var start = new CyclicBarrier(2);
        var pool = Executors.newFixedThreadPool(2);
        try {
            var first = pool.submit(() -> handleOnce(start, id, "first", original, other));
            var second = pool.submit(() -> handleOnce(start, id, "second", original, other));
            assertThat(List.of(first.get(20, TimeUnit.SECONDS), second.get(20, TimeUnit.SECONDS)))
                    .containsExactlyInAnyOrder(true, false);
        } finally {
            pool.shutdownNow();
        }

        IYQueComplain stored = complaints.findById(id).orElseThrow();
        assertThat(stored.getComplainUserContent()).isEqualTo("原投诉");
        assertThat(stored.getComplainUserPhone()).isEqualTo("原联系方式");
        assertThat(stored.getComplainTime().getTime()).isEqualTo(1609459200000L);
        assertThat(stored.getComplainType()).isEqualTo(102);
        assertThat(stored.getHandleState()).isEqualTo(2);
        assertThat(stored.getHandleTime()).isNotNull();
        assertThat(stored.getHandleWeUserId()).isIn("first", "second");
        assertThat(stored.getHandleContent()).isEqualTo(stored.getHandleWeUserId());
        assertThat(annexes.findById(original.getId())).contains(original);
        assertThat(annexes.findByComplainId(otherId)).containsExactly(other);
        assertThat(annexes.findByComplainId(id)).extracting("annexUrl")
                .containsExactlyInAnyOrder("original.jpg", stored.getHandleContent() + ".jpg");
    }

    private boolean handleOnce(CyclicBarrier start, Long id, String operator,
                               IYqueComplainAnnex original, IYqueComplainAnnex other) throws Exception {
        start.await(5, TimeUnit.SECONDS);
        try {
            service.handleComplaint(IYQueComplain.builder().id(id).handleWeUserId(operator).handleContent(operator)
                    .complainAnnexList(List.of(new IYqueComplainAnnex(original.getId(), id, 2, "overwrite.jpg"),
                            new IYqueComplainAnnex(other.getId(), id, 2, "move.jpg"),
                            new IYqueComplainAnnex(null, other.getComplainId(), null, operator + ".jpg"))).build());
            return true;
        } catch (IYqueException e) {
            assertThat(e.getMsg()).contains("已处理");
            return false;
        }
    }

    @Test
    void databaseFailureWhileInsertingEvidenceRollsBackAllHandlingChanges() {
        Long id = addComplaint();
        // 严格模式下超过 VARCHAR(255) 的第二个地址会在数据库写入时失败。
        var request = IYQueComplain.builder().id(id).handleContent("应回滚").handleWeUserId("handler")
                .complainAnnexList(List.of(new IYqueComplainAnnex(null, null, 2, "valid.jpg"),
                        new IYqueComplainAnnex(null, null, 2, "x".repeat(260)))).build();
        assertThatThrownBy(() -> service.handleComplaint(request)).hasRootCauseInstanceOf(SQLException.class);

        IYQueComplain stored = complaints.findById(id).orElseThrow();
        assertThat(stored.getHandleState()).isEqualTo(1);
        assertThat(stored.getHandleContent()).isNull();
        assertThat(stored.getHandleTime()).isNull();
        assertThat(stored.getHandleWeUserId()).isNull();
        assertThat(annexes.findByComplainId(id)).isEmpty();
    }

    @Test
    void materialIdIsAnExactFilterCombinedWithCategoryTitleAndSoftDeletion() {
        var rows = transaction.execute(status -> materialDao.saveAllAndFlush(List.of(
                IYqueMaterial.builder().title("设计 A").categoryId("news").delFlag(0).build(),
                IYqueMaterial.builder().title("设计 B").categoryId("photo").delFlag(0).build(),
                IYqueMaterial.builder().title("设计 C").categoryId("news").delFlag(1).build())));
        Long id = rows.get(0).getId();
        var page = PageRequest.of(0, 10);
        assertThat(materials.findAll(new IYqueMaterial(), page).getTotalElements()).isEqualTo(2);
        assertThat(materials.findAll(IYqueMaterial.builder().id(id).build(), page).getContent())
                .extracting("id").containsExactly(id);
        assertThat(materials.findAll(IYqueMaterial.builder().id(id).categoryId("photo").build(), page)).isEmpty();
        assertThat(materials.findAll(IYqueMaterial.builder().id(id).title("设计 B").build(), page)).isEmpty();
        assertThat(materials.findAll(IYqueMaterial.builder().id(rows.get(2).getId()).build(), page)).isEmpty();
    }
}
